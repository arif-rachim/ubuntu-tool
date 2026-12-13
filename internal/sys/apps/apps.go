// Package apps menyusun "peta aplikasi" server: semua yang sedang berjalan dan melayani sesuatu
// (container Docker, service systemd, proses yang dijalankan manual), beserta asal-usulnya —
// folder compose atau folder build, file unit, paket apt, user yang menjalankan, port, dan data.
//
// Semua pembacaan di sini hanya membaca: /proc, docker ps/inspect, docker compose config,
// systemctl show, dan dpkg -S.
package apps

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/arif-rachim/ubuntu-tool/internal/run"
	"github.com/arif-rachim/ubuntu-tool/internal/sys/docker"
	"github.com/arif-rachim/ubuntu-tool/internal/sys/ports"
	"github.com/arif-rachim/ubuntu-tool/internal/sys/procs"
	"github.com/arif-rachim/ubuntu-tool/internal/sys/systemd"
)

// Kind adalah jenis aplikasi.
type Kind string

const (
	KindDocker  Kind = "docker"
	KindService Kind = "service"
	KindProcess Kind = "proses"
)

// Field adalah satu baris keterangan.
type Field struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// Note adalah temuan: Warn untuk hal yang sebaiknya dibereskan, selain itu informasi.
type Note struct {
	Warn bool   `json:"warn"`
	Text string `json:"text"`
}

// App adalah satu aplikasi yang sedang berjalan.
type App struct {
	Kind    Kind     `json:"kind"`
	Name    string   `json:"name"`
	User    string   `json:"user"`
	Ports   []string `json:"ports,omitempty"`
	Origin  string   `json:"origin"` // ringkas: "compose shop", "paket apt nginx", "unit buatan admin", "manual (tmux)"
	Details []Field  `json:"details"`
	Notes   []Note   `json:"notes,omitempty"`
}

func (a *App) field(label, value string) {
	if strings.TrimSpace(value) != "" {
		a.Details = append(a.Details, Field{label, value})
	}
}

func (a *App) warn(text string) { a.Notes = append(a.Notes, Note{Warn: true, Text: text}) }
func (a *App) info(text string) { a.Notes = append(a.Notes, Note{Text: text}) }

// Warnings menghitung temuan yang perlu dibereskan.
func (a App) Warnings() int {
	n := 0
	for _, x := range a.Notes {
		if x.Warn {
			n++
		}
	}
	return n
}

// Report adalah hasil satu kali pemetaan.
type Report struct {
	Apps []App    `json:"apps"`
	Gaps []string `json:"gaps,omitempty"` // bagian yang tidak bisa dibaca, dan cara melengkapinya
}

// Env adalah ketergantungan pemetaan; diisi palsu saat test.
type Env struct {
	Runner   run.Runner
	ProcRoot string
	IsRoot   bool
	Docker   docker.Client
}

// owner adalah pemilik sekumpulan port yang belum menjadi App.
type owner struct {
	ports []string
	pid   int // proses perwakilan (PID terkecil)
}

type collector struct {
	ctx   context.Context
	env   Env
	procs map[int]*procs.Process
	rep   Report
}

func (c *collector) proc(pid int) *procs.Process {
	if pid <= 0 {
		return nil
	}
	if p, ok := c.procs[pid]; ok {
		return p
	}
	var out *procs.Process
	if p, err := procs.Read(c.env.ProcRoot, pid); err == nil {
		out = &p
	}
	c.procs[pid] = out
	return out
}

// Collect memetakan semua aplikasi yang berjalan.
func Collect(ctx context.Context, env Env) Report {
	c := &collector{ctx: ctx, env: env, procs: map[int]*procs.Process{}}

	// 1. Port yang listening, dikelompokkan per pemilik: container, unit systemd, atau proses lain.
	byContainer := map[string]bool{}
	byUnit := map[string]*owner{}
	byProc := map[string]*owner{}
	var procOrder, unitOrder []string
	unknown, denied := 0, 0
	snap, err := ports.ReadListeners(env.ProcRoot)
	if err != nil {
		c.rep.Gaps = append(c.rep.Gaps, "daftar port tidak terbaca: "+err.Error())
	}
	denied = snap.Denied
	for _, l := range snap.Listeners {
		label := listenLabel(l)
		if len(l.PIDs) == 0 {
			unknown++
			continue
		}
		seen := map[string]bool{}
		for _, pid := range l.PIDs {
			p := c.proc(pid)
			if p == nil {
				continue
			}
			var key string
			var m map[string]*owner
			isUnit := false
			switch {
			case p.Cgroup.Container != "":
				byContainer[p.Cgroup.Container] = true
				continue // port container diambil dari PortBindings docker
			case p.Name == "docker-proxy":
				continue // penerus port milik Docker; port-nya tampil di container
			case p.Cgroup.Service() && !p.Cgroup.UserUnit:
				key, m, isUnit = p.Cgroup.Unit, byUnit, true
			default:
				key, m = p.Cgroup.Unit+"|"+p.Exe+"|"+p.Name, byProc
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			o, ok := m[key]
			if !ok {
				o = &owner{pid: pid}
				m[key] = o
				if isUnit {
					unitOrder = append(unitOrder, key)
				} else {
					procOrder = append(procOrder, key)
				}
			}
			if pid < o.pid {
				o.pid = pid
			}
			o.ports = appendUnique(o.ports, label)
		}
	}

	// 2. Container Docker.
	c.collectDocker()

	// 3. Service systemd: buatan admin, atau yang membuka port.
	c.collectServices(byUnit, unitOrder)

	// 4. Proses lain yang membuka port: dijalankan manual, tmux/screen, pm2, systemd --user.
	for _, key := range procOrder {
		c.collectProcess(byProc[key])
	}

	if !env.IsRoot && (unknown > 0 || denied > 0) {
		c.rep.Gaps = append(c.rep.Gaps, fmt.Sprintf("%d port pemiliknya tidak terlihat, dan folder/program proses milik user lain tidak bisa dibaca tanpa root. "+
			"Untuk gambaran lengkap jalankan: sudo ubt apps", unknown))
	}
	sort.SliceStable(c.rep.Apps, func(i, j int) bool {
		a, b := c.rep.Apps[i], c.rep.Apps[j]
		if a.Kind != b.Kind {
			return kindRank(a.Kind) < kindRank(b.Kind)
		}
		return a.Name < b.Name
	})
	return c.rep
}

func kindRank(k Kind) int {
	switch k {
	case KindDocker:
		return 0
	case KindService:
		return 1
	}
	return 2
}

func listenLabel(l ports.Listener) string {
	return l.Local.String() + "/" + string(l.Proto)
}

func appendUnique(xs []string, v string) []string {
	for _, x := range xs {
		if x == v {
			return xs
		}
	}
	return append(xs, v)
}

// ---------------------------------------------------------------- Docker

func (c *collector) collectDocker() {
	dc := c.env.Docker
	if dc.Bin == "" {
		return
	}
	r := c.env.Runner
	ps := func() (string, string, error) {
		return r.Capture(c.ctx, dc.Command("ps", "--no-trunc", "--format", "{{json .}}"))
	}
	out, stderr, err := ps()
	if err != nil && !c.env.IsRoot && docker.Classify(stderr) == docker.NoPermission {
		dc.Sudo = true // sudo -n: berhasil bila kredensial sudo masih tersimpan
		out, stderr, err = ps()
	}
	if err != nil {
		switch docker.Classify(stderr + err.Error()) {
		case docker.NoPermission:
			c.rep.Gaps = append(c.rep.Gaps, "container Docker tidak bisa dibaca (tidak punya izin ke docker). Jalankan sudo ubt apps, atau masukkan user ke grup docker di modul Docker.")
		case docker.NotInstalled:
		case docker.DaemonDown:
			c.rep.Gaps = append(c.rep.Gaps, "Docker terpasang tetapi daemon-nya tidak berjalan, jadi tidak ada container yang dibaca.")
		default:
			if msg := strings.TrimSpace(stderr); msg != "" {
				c.rep.Gaps = append(c.rep.Gaps, "Docker tidak bisa dibaca: "+firstLine(msg))
			}
		}
		return
	}
	cs := docker.ParseContainers(out)
	if len(cs) == 0 {
		return
	}
	ids := make([]string, len(cs))
	for i, ct := range cs {
		ids[i] = ct.ID
	}
	out, _, err = r.Capture(c.ctx, dc.Command(append([]string{"inspect"}, ids...)...))
	if err != nil {
		c.rep.Gaps = append(c.rep.Gaps, "detail container (docker inspect) tidak terbaca")
		return
	}
	infos, err := docker.ParseInspectAll(out)
	if err != nil {
		return
	}

	// Image: satu panggilan untuk semua image yang dipakai.
	images := map[string]docker.ImageInfo{}
	var imgIDs []string
	for _, in := range infos {
		if in.ImageID != "" {
			if _, ok := images[in.ImageID]; !ok {
				images[in.ImageID] = docker.ImageInfo{}
				imgIDs = append(imgIDs, in.ImageID)
			}
		}
	}
	if len(imgIDs) > 0 {
		if out, _, err := r.Capture(c.ctx, dc.Command(append([]string{"inspect", "--type", "image"}, imgIDs...)...)); err == nil {
			if list, err := docker.ParseImageInfos(out); err == nil {
				for _, im := range list {
					images[im.ID] = im
				}
			}
		}
	}

	// Compose: satu `docker compose config` per project untuk tahu folder build tiap service.
	type composeResult struct {
		services map[string]docker.ComposeService
		err      string
	}
	composes := map[string]composeResult{}
	for _, in := range infos {
		cp := docker.ComposeFromLabels(in.Config.Labels)
		if cp.Project == "" || (cp.Dir == "" && len(cp.Files) == 0) {
			continue
		}
		key := cp.Project + "|" + cp.Dir + "|" + strings.Join(cp.Files, ",")
		if _, ok := composes[key]; ok {
			continue
		}
		res := composeResult{}
		out, stderr, err := r.Capture(c.ctx, dc.ComposeConfigCommand(cp))
		if err == nil {
			res.services, err = docker.ParseComposeConfig(out)
		}
		if err != nil {
			res.err = firstLine(strings.TrimSpace(stderr))
			if res.err == "" {
				res.err = err.Error()
			}
		}
		composes[key] = res
	}

	for _, in := range infos {
		cp := docker.ComposeFromLabels(in.Config.Labels)
		var svc *docker.ComposeService
		composeErr := ""
		if cp.Project != "" {
			res := composes[cp.Project+"|"+cp.Dir+"|"+strings.Join(cp.Files, ",")]
			if s, ok := res.services[cp.Service]; ok {
				svc = &s
			}
			composeErr = res.err
		}
		c.rep.Apps = append(c.rep.Apps, c.containerApp(in, cp, svc, composeErr, images[in.ImageID]))
	}
}

func (c *collector) containerApp(in docker.Inspect, cp docker.Compose, svc *docker.ComposeService, composeErr string, img docker.ImageInfo) App {
	a := App{Kind: KindDocker, Name: in.ShortName(), Origin: "docker run"}

	// User di dalam container: kosong berarti root (bawaan hampir semua image).
	a.User = in.Config.User
	if a.User == "" {
		a.User = "root"
	}
	if cp.Project != "" {
		a.Origin = "compose " + cp.Project
	}

	// Asal image & kode sumber.
	a.field("Image", in.Config.Image)
	switch {
	case svc != nil && svc.Build != nil:
		df := svc.Build.Dockerfile
		if df == "" {
			df = "Dockerfile"
		}
		a.field("Dibangun dari", svc.Build.Context+" ("+df+")")
		if dirMissing(svc.Build.Context) {
			a.warn("Folder build " + svc.Build.Context + " sudah tidak ada: container tidak bisa dibangun ulang dari server ini.")
		}
	case img.Pulled():
		a.field("Asal image", "diunduh dari registry "+img.Registry())
	case img.ID != "":
		a.field("Asal image", "dibuat di server ini (docker build/commit); folder sumbernya tidak tercatat di image")
		if cp.Project == "" {
			a.info("Image ini tidak ada di registry mana pun: bila server rusak, image ini ikut hilang. Simpan Dockerfile-nya di git, atau push ke registry.")
		}
	}
	a.field("Kode sumber", img.SourceURL())

	if cp.Project != "" {
		project := cp.Project
		if cp.Service != "" {
			project += ", service " + cp.Service
		}
		a.field("Compose", project)
		a.field("Folder compose", cp.Dir)
		a.field("File compose", strings.Join(cp.Files, ", "))
		a.field("Kelola", cp.ComposeCommand("ps"))
		if dirMissing(cp.Dir) {
			a.warn("Folder compose " + cp.Dir + " sudah tidak ada (dipindah/dihapus). Container tetap berjalan, tetapi `docker compose` tidak bisa lagi mengelolanya.")
		} else if composeErr != "" {
			a.info("File compose tidak bisa dibaca untuk mencari folder build: " + composeErr)
		}
	}

	userNote := "user di dalam container"
	if in.Config.User == "" {
		userNote = "root — bawaan image, tidak diatur"
	}
	a.field("User", a.User+" ("+userNote+")")
	if p := c.proc(in.State.Pid); p != nil {
		a.field("User di server", p.User+" (UID "+strconv.Itoa(p.UID)+", PID "+strconv.Itoa(p.PID)+")")
	}
	a.field("Workdir", in.Config.WorkingDir)
	a.field("Command", strings.TrimSpace(strings.Join(append(append([]string{}, in.Config.Entrypoint...), in.Config.Cmd...), " ")))

	for ctrPort, binds := range in.HostConfig.PortBindings {
		for _, b := range binds {
			host := b.HostIP
			if host == "" {
				host = "0.0.0.0"
			}
			a.Ports = append(a.Ports, host+":"+b.HostPort+"→"+ctrPort)
			if host == "0.0.0.0" || host == "::" {
				a.warn("Port " + b.HostPort + " terbuka ke semua alamat dan Docker melewati ufw. Bila hanya untuk reverse proxy, publish sebagai 127.0.0.1:" + b.HostPort + ":" + strings.Split(ctrPort, "/")[0] + ".")
			}
		}
	}
	sort.Strings(a.Ports)

	for _, m := range in.Mounts {
		switch m.Type {
		case "volume":
			a.field("Data", "volume "+m.Name+" → "+m.Destination+" (di server: "+m.Source+")")
		case "bind":
			a.field("Data", "folder server "+m.Source+" → "+m.Destination)
		}
	}

	policy := in.HostConfig.RestartPolicy.Name
	if policy == "" {
		policy = "no"
	}
	a.field("Restart", policy)
	if policy == "no" {
		a.warn("Restart policy \"no\": container ini TIDAK jalan lagi setelah server reboot. Tambahkan restart: unless-stopped (compose) atau --restart unless-stopped.")
	}
	if in.Config.User == "" && (cp.Project != "" || len(a.Ports) > 0) {
		a.info("Proses di dalam container berjalan sebagai root. Wajar untuk banyak image resmi, tetapi untuk image aplikasimu sendiri sebaiknya tambahkan USER di Dockerfile.")
	}
	if t, err := time.Parse(time.RFC3339Nano, in.State.StartedAt); err == nil && !t.IsZero() {
		a.field("Berjalan sejak", t.Local().Format("2006-01-02 15:04"))
	}
	return a
}

// dirMissing melaporkan folder yang pasti tidak ada. Folder yang tidak bisa diperiksa karena izin
// dianggap ada, supaya tidak muncul peringatan palsu.
func dirMissing(dir string) bool {
	if dir == "" || !strings.HasPrefix(dir, "/") {
		return false
	}
	_, err := os.Stat(dir)
	return errors.Is(err, os.ErrNotExist)
}

// ---------------------------------------------------------------- systemd

var serviceProps = []string{"Id", "Description", "User", "Group", "DynamicUser", "ExecStart", "WorkingDirectory",
	"FragmentPath", "MainPID", "UnitFileState", "Restart", "ActiveEnterTimestamp"}

// adminUnitDir: unit di sini ditulis admin (atau ubt), bukan dipasang paket.
const adminUnitDir = "/etc/systemd/system/"

func (c *collector) collectServices(byUnit map[string]*owner, withPorts []string) {
	units, err := systemd.List(c.ctx, c.env.Runner, false)
	if err != nil {
		if !errors.Is(err, systemd.ErrNoSystemd) {
			c.rep.Gaps = append(c.rep.Gaps, "daftar service systemd tidak terbaca: "+err.Error())
		}
		return
	}
	var running []string
	for _, u := range units {
		if u.Active == "active" && u.Sub == "running" {
			running = append(running, u.Name)
		}
	}
	for _, u := range withPorts { // unit yang membuka port tetapi tidak berstatus running (jarang)
		running = appendUnique(running, u)
	}
	if len(running) == 0 {
		return
	}
	args := append([]string{"systemctl", "show"}, running...)
	args = append(args, "--property="+strings.Join(serviceProps, ","), "--no-pager")
	out, _, err := c.env.Runner.Capture(c.ctx, run.Command{Argv: args})
	if err != nil {
		c.rep.Gaps = append(c.rep.Gaps, "detail service (systemctl show) tidak terbaca")
		return
	}
	var picked []systemd.Details
	var paths []string
	for _, props := range systemd.ParseShow(out) {
		d := systemd.Details{Props: props}
		frag := d.Get("FragmentPath")
		_, hasPorts := byUnit[d.Get("Id")]
		if !hasPorts && !strings.HasPrefix(frag, adminUnitDir) {
			continue // service bawaan sistem tanpa port: bukan "aplikasi"
		}
		picked = append(picked, d)
		paths = append(paths, packagePaths(frag)...)
		if p := c.proc(int(d.Int("MainPID"))); p != nil && p.Exe != "" {
			paths = append(paths, p.Exe)
		} else if exe := firstField(d.Command("ExecStart")); strings.HasPrefix(exe, "/") {
			paths = append(paths, exe)
		}
	}
	pkgs := c.packagesOf(paths)
	for _, d := range picked {
		c.rep.Apps = append(c.rep.Apps, c.serviceApp(d, byUnit[d.Get("Id")], pkgs))
	}
}

func (c *collector) serviceApp(d systemd.Details, o *owner, pkgs map[string]string) App {
	id := d.Get("Id")
	frag := d.Get("FragmentPath")
	a := App{Kind: KindService, Name: id}
	if o != nil {
		a.Ports = o.ports
	}
	p := c.proc(int(d.Int("MainPID")))

	switch {
	case d.Get("DynamicUser") == "yes":
		a.User = "dinamis (DynamicUser)"
	case p != nil:
		a.User = p.User
	case d.Get("User") != "":
		a.User = d.Get("User")
	default:
		a.User = "root"
	}

	fragPkg := pkgFor(pkgs, frag)
	admin := strings.HasPrefix(frag, adminUnitDir) && fragPkg == ""
	switch {
	case fragPkg != "":
		a.Origin = "paket apt " + fragPkg
	case admin:
		a.Origin = "unit buatan admin"
	default:
		a.Origin = "systemd"
	}

	a.field("Deskripsi", d.Get("Description"))
	a.field("File unit", frag)
	cmd := d.Command("ExecStart")
	a.field("Command", cmd)
	exe := firstField(cmd)
	if p != nil && p.Exe != "" {
		exe = p.Exe
	}
	if exe != "" {
		if pkg := pkgFor(pkgs, exe); pkg != "" {
			a.field("Program", exe+" (dari paket "+pkg+")")
		} else if strings.HasPrefix(exe, "/") {
			a.field("Program", exe+" (bukan dari paket apt — hasil build/salinan manual)")
		}
	}
	wd := d.Get("WorkingDirectory")
	if wd == "" && p != nil && p.Cwd != "" && p.Cwd != "/" {
		wd = p.Cwd
	}
	a.field("Folder kerja", wd)
	user := a.User
	if d.Get("Group") != "" {
		user += " (grup " + d.Get("Group") + ")"
	}
	a.field("User", user)
	boot := d.Get("UnitFileState")
	a.field("Saat boot", bootText(boot))
	a.field("Restart", d.Get("Restart"))
	if t := d.Since("ActiveEnterTimestamp"); !t.IsZero() {
		a.field("Berjalan sejak", t.Local().Format("2006-01-02 15:04"))
	}
	a.field("Kelola", "sudo systemctl restart "+id+"   ·   log: journalctl -u "+id)

	if boot != "enabled" && boot != "static" && boot != "indirect" && boot != "alias" && boot != "generated" {
		a.warn("Service ini tidak dinyalakan otomatis saat boot (status: " + orDash(boot) + "). Aktifkan dengan: sudo systemctl enable " + id)
	}
	if admin {
		if a.User == "root" {
			a.warn("Aplikasi buatan admin berjalan sebagai root. Bila aplikasinya dibobol, penyerang langsung punya akses penuh. Tambahkan User= dengan user khusus di file unit.")
		}
		if r := d.Get("Restart"); r == "" || r == "no" {
			a.info("Tidak di-restart otomatis bila crash. Tambahkan Restart=on-failure di file unit.")
		}
	}
	return a
}

func bootText(state string) string {
	switch state {
	case "enabled":
		return "dinyalakan otomatis (enabled)"
	case "disabled":
		return "TIDAK dinyalakan otomatis (disabled)"
	case "static", "indirect", "generated", "alias":
		return "dinyalakan oleh unit/aturan lain (" + state + ")"
	case "":
		return ""
	}
	return state
}

// packagePaths mengembalikan path untuk dpkg -S. Ubuntu 24.04 memakai /usr/lib (merged-usr),
// tetapi database dpkg kadang mencatat path lamanya di /lib, jadi keduanya ditanyakan.
func packagePaths(path string) []string {
	switch {
	case path == "" || strings.HasPrefix(path, "/run/"):
		return nil
	case strings.HasPrefix(path, "/usr/lib/"):
		return []string{path, strings.TrimPrefix(path, "/usr")}
	case strings.HasPrefix(path, "/lib/"):
		return []string{path, "/usr" + path}
	}
	return []string{path}
}

func pkgFor(pkgs map[string]string, path string) string {
	for _, p := range packagePaths(path) {
		if pkg := pkgs[p]; pkg != "" {
			return pkg
		}
	}
	return ""
}

// packagesOf menanyakan paket pemilik beberapa path sekaligus dengan dpkg -S.
func (c *collector) packagesOf(paths []string) map[string]string {
	var uniq []string
	seen := map[string]bool{}
	for _, p := range paths {
		if p != "" && !seen[p] {
			seen[p] = true
			uniq = append(uniq, p)
		}
	}
	if len(uniq) == 0 {
		return nil
	}
	// dpkg -S keluar dengan kode 1 bila ada path yang bukan milik paket; hasil yang lain tetap dipakai.
	out, _, _ := c.env.Runner.Capture(c.ctx, run.Command{Argv: append([]string{"dpkg", "-S"}, uniq...)})
	return ParseDpkgSearch(out)
}

// ParseDpkgSearch membaca output `dpkg -S`: "paket1, paket2: /path".
func ParseDpkgSearch(out string) map[string]string {
	res := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "diversion ") {
			continue
		}
		pkg, path, ok := strings.Cut(line, ": ")
		if !ok || !strings.HasPrefix(path, "/") {
			continue
		}
		pkg, _, _ = strings.Cut(pkg, ",")
		pkg, _, _ = strings.Cut(pkg, ":") // nginx-core:amd64 → nginx-core
		res[strings.TrimSpace(path)] = strings.TrimSpace(pkg)
	}
	return res
}

// ---------------------------------------------------------------- proses lain

func (c *collector) collectProcess(o *owner) {
	p := c.proc(o.pid)
	if p == nil {
		return
	}
	a := App{Kind: KindProcess, Name: p.Name, User: p.User, Ports: o.ports}

	var chain []string
	manager := ""
	for cur, depth := p, 0; cur != nil && cur.PPID > 1 && depth < 12; depth++ {
		parent := c.proc(cur.PPID)
		if parent == nil {
			break
		}
		chain = append(chain, parent.Name+" ("+strconv.Itoa(parent.PID)+")")
		line := strings.ToLower(parent.CommandLine())
		switch {
		case manager != "":
		case strings.HasPrefix(line, "pm2"):
			manager = "pm2"
		case strings.HasPrefix(parent.Name, "tmux"):
			manager = "tmux"
		case strings.EqualFold(parent.Name, "screen"):
			manager = "screen"
		case parent.Name == "supervisord":
			manager = "supervisor"
		}
		cur = parent
	}
	unit := p.Cgroup.Unit
	switch {
	case manager == "pm2":
		a.Origin = "pm2"
		a.info("Dikelola pm2. Pastikan `pm2 startup` dan `pm2 save` sudah dijalankan oleh user " + p.User + ", supaya aplikasi jalan lagi setelah reboot.")
	case manager == "supervisor":
		a.Origin = "supervisor"
	case manager != "":
		a.Origin = "manual (" + manager + ")"
		a.warn("Dijalankan manual di dalam " + manager + ": TIDAK jalan lagi setelah server reboot. Jadikan service systemd (menu Service → pasang service baru).")
	case strings.HasPrefix(unit, "session-"):
		a.Origin = "manual (sesi login)"
		a.warn("Dijalankan manual dari sesi login (mis. lewat nohup atau &): TIDAK jalan lagi setelah reboot. Jadikan service systemd (menu Service → pasang service baru).")
	case p.Cgroup.UserUnit:
		a.Origin = "systemd --user (" + unit + ")"
		a.info("Service milik user " + p.User + ". Agar tetap jalan tanpa login: sudo loginctl enable-linger " + p.User)
	case unit == "cron.service":
		a.Origin = "dari cron"
	case unit != "":
		a.Origin = unit
	default:
		a.Origin = "tidak diketahui"
	}

	if p.Exe != "" {
		prog := p.Exe
		if pkg := pkgFor(c.packagesOf([]string{p.Exe}), p.Exe); pkg != "" {
			prog += " (dari paket " + pkg + ")"
		}
		a.field("Program", prog)
	}
	a.field("Command", p.CommandLine())
	if p.Cwd != "" && p.Cwd != "/" {
		a.field("Folder kerja", p.Cwd+" (biasanya folder aplikasinya)")
	}
	a.field("User", p.User+" (UID "+strconv.Itoa(p.UID)+")")
	a.field("PID", strconv.Itoa(p.PID))
	if !p.Started.IsZero() {
		a.field("Berjalan sejak", p.Started.Local().Format("2006-01-02 15:04"))
	}
	if len(chain) > 0 {
		a.field("Dijalankan oleh", strings.Join(chain, " ← "))
	}
	a.field("Cgroup", unit)
	if p.Denied {
		a.info("Program dan folder kerja tidak terbaca tanpa root. Jalankan sudo ubt apps untuk melihatnya.")
	}
	if p.User == "root" && a.Origin != "tidak diketahui" {
		a.warn("Berjalan sebagai root. Aplikasi yang membuka port sebaiknya memakai user khusus.")
	}
	c.rep.Apps = append(c.rep.Apps, a)
}

func firstField(s string) string {
	f := strings.Fields(s)
	if len(f) == 0 {
		return ""
	}
	return filepath.Clean(f[0])
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}
