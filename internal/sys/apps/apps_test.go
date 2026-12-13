package apps

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arif-rachim/ubuntu-tool/internal/run"
	"github.com/arif-rachim/ubuntu-tool/internal/sys/docker"
)

// prefixRunner menjawab command berdasarkan awalan argv-nya.
type prefixRunner struct {
	answers map[string]string
	calls   []string
}

func (r *prefixRunner) Capture(_ context.Context, c run.Command) (string, string, error) {
	line := strings.Join(c.Argv, " ")
	r.calls = append(r.calls, line)
	best := ""
	for prefix := range r.answers {
		if strings.HasPrefix(line, prefix) && len(prefix) > len(best) {
			best = prefix
		}
	}
	if best == "" {
		return "", "tidak dikenal", errors.New("exit status 1")
	}
	return r.answers[best], "", nil
}

func find(rep Report, name string) *App {
	for i := range rep.Apps {
		if rep.Apps[i].Name == name {
			return &rep.Apps[i]
		}
	}
	return nil
}

func detail(a *App, label string) string {
	for _, f := range a.Details {
		if f.Label == label {
			return f.Value
		}
	}
	return ""
}

func hasNote(a *App, warn bool, part string) bool {
	for _, n := range a.Notes {
		if n.Warn == warn && strings.Contains(n.Text, part) {
			return true
		}
	}
	return false
}

func TestPetaContainerCompose(t *testing.T) {
	srv := t.TempDir()
	api := filepath.Join(srv, "api")
	if err := os.Mkdir(api, 0o755); err != nil {
		t.Fatal(err)
	}
	r := &prefixRunner{answers: map[string]string{
		"docker ps": `{"ID":"aaa","Names":"shop-api-1","State":"running"}
{"ID":"bbb","Names":"cache","State":"running"}`,
		"docker inspect ": `[{"Id":"aaa","Name":"/shop-api-1","Image":"sha256:img1",
		  "State":{"Pid":0,"Running":true,"StartedAt":"2026-12-01T10:00:00Z"},
		  "Config":{"Image":"shop-api","User":"node","WorkingDir":"/app","Cmd":["node","server.js"],
		    "Labels":{"com.docker.compose.project":"shop","com.docker.compose.service":"api",
		      "com.docker.compose.project.working_dir":"` + srv + `","com.docker.compose.project.config_files":"` + srv + `/compose.yml"}},
		  "HostConfig":{"RestartPolicy":{"Name":"unless-stopped"},"PortBindings":{"3000/tcp":[{"HostIp":"127.0.0.1","HostPort":"3000"}]}},
		  "Mounts":[{"Type":"bind","Source":"` + srv + `/uploads","Destination":"/app/uploads","RW":true}]},
		 {"Id":"bbb","Name":"/cache","Image":"sha256:img2","State":{"Running":true},
		  "Config":{"Image":"redis:7","Labels":{}},
		  "HostConfig":{"RestartPolicy":{"Name":""},"PortBindings":{"6379/tcp":[{"HostIp":"","HostPort":"6379"}]}},
		  "Mounts":[{"Type":"volume","Name":"redisdata","Source":"/var/lib/docker/volumes/redisdata/_data","Destination":"/data","RW":true}]}]`,
		"docker inspect --type image": `[{"Id":"sha256:img1","RepoDigests":[],"Config":{"Labels":{"org.opencontainers.image.source":"https://github.com/acme/shop"}}},
		 {"Id":"sha256:img2","RepoDigests":["redis@sha256:abc"],"Config":{"Labels":{}}}]`,
		"docker compose config --format json --project-directory " + srv: `{"services":{"api":{"build":{"context":"` + api + `","dockerfile":"Dockerfile.prod"},"image":"shop-api"}}}`,
	}}
	rep := Collect(context.Background(), Env{Runner: r, ProcRoot: t.TempDir(), IsRoot: true, Docker: docker.Client{Bin: "/usr/bin/docker"}})

	a := find(rep, "shop-api-1")
	if a == nil {
		t.Fatalf("container compose tidak ada: %+v\n%v", rep, r.calls)
	}
	if a.Origin != "compose shop" || a.User != "node" {
		t.Errorf("asal/user = %q / %q", a.Origin, a.User)
	}
	for label, want := range map[string]string{
		"Dibangun dari":  api + " (Dockerfile.prod)",
		"Folder compose": srv,
		"File compose":   srv + "/compose.yml",
		"Kode sumber":    "https://github.com/acme/shop",
		"Kelola":         "cd " + srv + " && docker compose ps",
		"Data":           "folder server " + srv + "/uploads → /app/uploads",
	} {
		if got := detail(a, label); got != want {
			t.Errorf("%s = %q, ingin %q", label, got, want)
		}
	}
	if len(a.Ports) != 1 || a.Ports[0] != "127.0.0.1:3000→3000/tcp" || a.Warnings() != 0 {
		t.Errorf("port/temuan = %v / %+v", a.Ports, a.Notes)
	}

	c := find(rep, "cache")
	if c == nil || c.User != "root" || c.Origin != "docker run" {
		t.Fatalf("container biasa = %+v", c)
	}
	if !strings.Contains(detail(c, "Asal image"), "registry redis") {
		t.Errorf("asal image = %q", detail(c, "Asal image"))
	}
	if !hasNote(c, true, "melewati ufw") || !hasNote(c, true, "TIDAK jalan lagi setelah server reboot") {
		t.Errorf("temuan container biasa = %+v", c.Notes)
	}
	if !strings.Contains(detail(c, "Data"), "/var/lib/docker/volumes/redisdata/_data") {
		t.Errorf("lokasi volume = %q", detail(c, "Data"))
	}
}

func TestFolderComposeHilang(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "sudah-dihapus")
	r := &prefixRunner{answers: map[string]string{
		"docker ps": `{"ID":"aaa","Names":"x","State":"running"}`,
		"docker inspect ": `[{"Id":"aaa","Name":"/x","Config":{"Image":"x","User":"app","Labels":{"com.docker.compose.project":"old",
		  "com.docker.compose.project.working_dir":"` + gone + `"}},"HostConfig":{"RestartPolicy":{"Name":"always"}}}]`,
	}}
	rep := Collect(context.Background(), Env{Runner: r, ProcRoot: t.TempDir(), IsRoot: true, Docker: docker.Client{Bin: "/usr/bin/docker"}})
	if a := find(rep, "x"); a == nil || !hasNote(a, true, "sudah tidak ada") {
		t.Errorf("folder compose hilang tidak dilaporkan: %+v", a)
	}
}

func TestPetaServiceSystemd(t *testing.T) {
	r := &prefixRunner{answers: map[string]string{
		"systemctl list-units": `[{"unit":"myapp.service","load":"loaded","active":"active","sub":"running"},
		  {"unit":"cron.service","load":"loaded","active":"active","sub":"running"},
		  {"unit":"worker.service","load":"loaded","active":"active","sub":"running"}]`,
		"systemctl list-unit-files": `[]`,
		"systemctl show": `Id=myapp.service
Description=Aplikasi toko
User=
FragmentPath=/etc/systemd/system/myapp.service
ExecStart={ path=/opt/myapp/bin/server ; argv[]=/opt/myapp/bin/server --port 8080 ; ignore_errors=no }
WorkingDirectory=/opt/myapp
MainPID=0
UnitFileState=disabled
Restart=no

Id=cron.service
FragmentPath=/usr/lib/systemd/system/cron.service
MainPID=0
UnitFileState=enabled

Id=worker.service
User=worker
FragmentPath=/etc/systemd/system/worker.service
ExecStart={ path=/usr/bin/node ; argv[]=/usr/bin/node /srv/worker/index.js ; }
WorkingDirectory=/srv/worker
MainPID=0
UnitFileState=enabled
Restart=on-failure
`,
		"dpkg -S": "nodejs: /usr/bin/node\ncron: /lib/systemd/system/cron.service\n",
	}}
	rep := Collect(context.Background(), Env{Runner: r, ProcRoot: t.TempDir(), IsRoot: true})
	if find(rep, "cron.service") != nil {
		t.Error("service bawaan paket tanpa port tidak perlu masuk peta")
	}
	a := find(rep, "myapp.service")
	if a == nil {
		t.Fatalf("service buatan admin tidak ada: %+v", rep.Apps)
	}
	if a.Origin != "unit buatan admin" || a.User != "root" || detail(a, "Folder kerja") != "/opt/myapp" {
		t.Errorf("myapp = %+v", a)
	}
	if !strings.Contains(detail(a, "Program"), "bukan dari paket apt") {
		t.Errorf("program = %q", detail(a, "Program"))
	}
	if !hasNote(a, true, "tidak dinyalakan otomatis saat boot") || !hasNote(a, true, "berjalan sebagai root") || !hasNote(a, false, "Restart=on-failure") {
		t.Errorf("temuan myapp = %+v", a.Notes)
	}
	w := find(rep, "worker.service")
	if w == nil || w.User != "worker" || w.Warnings() != 0 || !strings.Contains(detail(w, "Program"), "dari paket nodejs") {
		t.Errorf("worker = %+v", w)
	}
}

func TestParseDpkgSearch(t *testing.T) {
	got := ParseDpkgSearch("nginx-core:amd64: /usr/sbin/nginx\ndiversion by x from: /a\nsystemd, udev: /lib/systemd/systemd-udevd\ndpkg-query: no path found matching pattern /opt/x\n")
	if got["/usr/sbin/nginx"] != "nginx-core" || got["/lib/systemd/systemd-udevd"] != "systemd" || len(got) != 2 {
		t.Errorf("dpkg -S = %v", got)
	}
}

func TestPackagePathsMergedUsr(t *testing.T) {
	pkgs := map[string]string{"/lib/systemd/system/ssh.service": "openssh-server"}
	if got := pkgFor(pkgs, "/usr/lib/systemd/system/ssh.service"); got != "openssh-server" {
		t.Errorf("merged-usr = %q", got)
	}
}
