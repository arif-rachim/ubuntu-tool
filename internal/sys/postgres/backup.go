package postgres

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/arif-rachim/ubuntu-tool/internal/risk"
	"github.com/arif-rachim/ubuntu-tool/internal/run"
)

// DefaultBackupDir adalah tempat cadangan bawaan: di luar direktori data, tetapi tetap milik postgres.
const DefaultBackupDir = "/var/backups/postgresql"

// BackupGroup adalah grup sistem yang anggotanya boleh membaca berkas cadangan tanpa sudo.
// Direktori cadangan dibuat 2750 postgres:pgbackup dan berkasnya 0640: anggota grup bisa melihat,
// menyalin, dan mengunduh cadangan, sementara user lain di server (www-data, aplikasi) tetap tidak bisa.
const BackupGroup = "pgbackup"

// BackupScriptPath adalah script cadangan otomatis yang dipasang ubt.
const BackupScriptPath = "/usr/local/bin/ubt-pg-backup"

// Format cadangan yang didukung.
const (
	FormatCustom = "custom" // pg_dump -F c: bisa dipulihkan sebagian, bisa dikompres
	FormatPlain  = "plain"  // .sql biasa: bisa dibaca & diedit teksnya
)

// BackupFile adalah satu berkas cadangan yang ditemukan di direktori cadangan.
type BackupFile struct {
	Path    string
	Name    string
	Size    int64
	ModTime time.Time
	Format  string
	DB      string // nama database ditebak dari nama berkas
}

// Custom melaporkan apakah berkas ini format custom (dipulihkan dengan pg_restore).
func (b BackupFile) Custom() bool { return b.Format == FormatCustom }

// BackupName membangun nama berkas cadangan: namadb-2026-09-22-1430.dump.
func BackupName(db string, format string, now time.Time) string {
	ext := ".dump"
	if format == FormatPlain {
		ext = ".sql"
	}
	return run.FileName(db) + "-" + now.Format("2006-01-02-1504") + ext
}

// DetectFormat menebak format berkas cadangan: berkas custom diawali tanda "PGDMP".
// Bila isinya tidak bisa dibaca, tebakan memakai ekstensi (.sql = teks, selain itu custom).
func DetectFormat(path string) string {
	if f, err := os.Open(path); err == nil {
		defer f.Close()
		head := make([]byte, 5)
		if n, _ := io.ReadFull(f, head); n == 5 {
			if string(head) == "PGDMP" {
				return FormatCustom
			}
			return FormatPlain
		}
	}
	if strings.EqualFold(filepath.Ext(path), ".sql") {
		return FormatPlain
	}
	return FormatCustom
}

// Access menggambarkan apakah user yang menjalankan ubt bisa membaca direktori cadangan.
type Access struct {
	Readable    bool // isi direktori bisa dibaca (atau direktori belum ada)
	Exists      bool
	GroupExists bool // grup pgbackup sudah ada
	Member      bool // user terdaftar sebagai anggota pgbackup di /etc/group
	Active      bool // proses ini sudah membawa grup pgbackup (berlaku setelah login ulang)
}

// NeedsRelogin: user sudah dimasukkan ke grup, tetapi sesi login ini belum membawanya.
func (a Access) NeedsRelogin() bool { return !a.Readable && a.Member && !a.Active }

// CheckAccess memeriksa akses user ke direktori cadangan. Hanya membaca.
func CheckAccess(dir, username string) Access {
	var a Access
	_, err := os.ReadDir(dir)
	switch {
	case err == nil:
		a.Readable, a.Exists = true, true
	case errors.Is(err, os.ErrNotExist):
		a.Readable = true
	default:
		a.Exists = true
	}
	g, err := user.LookupGroup(BackupGroup)
	if err != nil {
		return a
	}
	a.GroupExists = true
	gid, _ := strconv.Atoi(g.Gid)
	if gids, err := os.Getgroups(); err == nil {
		for _, x := range gids {
			if x == gid {
				a.Active = true
			}
		}
	}
	if u, err := user.Lookup(username); err == nil {
		if ids, err := u.GroupIds(); err == nil {
			for _, id := range ids {
				if id == g.Gid {
					a.Member = true
				}
			}
		}
	}
	return a
}

// FindBackups mencari berkas cadangan di sebuah direktori, terbaru dulu.
// Direktori yang tidak bisa dibaca (user belum anggota grup pgbackup) menghasilkan daftar kosong.
func FindBackups(dir string) []BackupFile {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []BackupFile
	for _, e := range entries {
		name := e.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if e.IsDir() || (ext != ".dump" && ext != ".sql") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		f := BackupFile{Path: filepath.Join(dir, name), Name: name, Size: info.Size(), ModTime: info.ModTime(), Format: FormatCustom}
		if ext == ".sql" {
			f.Format = FormatPlain
		}
		base := strings.TrimSuffix(name, filepath.Ext(name))
		if i := strings.LastIndex(base, "-20"); i > 0 {
			base = base[:i]
		}
		f.DB = base
		out = append(out, f)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ModTime.After(out[b].ModTime) })
	return out
}

// ValidBackupDir memeriksa direktori cadangan: harus path absolut.
func ValidBackupDir(s string) error {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "/") {
		return errors.New("tulis path lengkap, mis. " + DefaultBackupDir)
	}
	if strings.HasPrefix(s, "/etc/") || strings.HasPrefix(s, "/var/lib/postgresql") {
		return errors.New("jangan simpan cadangan di direktori konfigurasi atau direktori data PostgreSQL")
	}
	return nil
}

// ValidBackupFile memeriksa berkas cadangan yang akan dipulihkan.
func ValidBackupFile(s string) error {
	s = strings.TrimSpace(s)
	if s == "" {
		return errors.New("path berkas cadangan wajib diisi")
	}
	fi, err := os.Stat(s)
	switch {
	case err != nil:
		return errors.New("berkas tidak ditemukan: " + s)
	case fi.IsDir():
		return errors.New(s + " adalah direktori, bukan berkas cadangan")
	}
	return nil
}

// groupCommand membuat grup pgbackup bila belum ada.
func groupCommand() run.Command {
	return run.Command{
		Title: "Siapkan grup " + BackupGroup, Argv: []string{"groupadd", "-f", "--system", BackupGroup}, NeedsRoot: true,
		Explain: []run.Line{
			{Token: "groupadd --system " + BackupGroup, Meaning: "grup khusus untuk orang yang boleh membaca berkas cadangan"},
			{Token: "-f", Meaning: "tidak error bila grupnya sudah ada"},
		},
		Effect: "Grup " + BackupGroup + " tersedia. Belum ada user yang otomatis menjadi anggotanya.",
		Risk:   risk.Safe,
	}
}

// ensureDirCommands menyiapkan grup pgbackup dan direktori cadangan 2750 postgres:pgbackup.
func ensureDirCommands(dir string) []run.Command {
	return []run.Command{groupCommand(), {
		Title: "Siapkan direktori cadangan " + dir, Argv: []string{"install", "-d", "-m", "2750", "-o", SuperUser, "-g", BackupGroup, dir}, NeedsRoot: true,
		Explain: []run.Line{
			{Token: "install -d", Meaning: "buat direktori bila belum ada; bila sudah ada, pemilik & izinnya disamakan"},
			{Token: "-o postgres -g " + BackupGroup, Meaning: "pg_dump (user postgres) bisa menulis; anggota grup " + BackupGroup + " bisa membaca"},
			{Token: "-m 2750", Meaning: "user lain di server tidak bisa masuk sama sekali — cadangan berisi seluruh data; angka 2 (setgid) membuat berkas baru otomatis ikut grup " + BackupGroup},
		},
		Effect: "Direktori siap ditulis oleh proses pg_dump yang berjalan sebagai postgres.",
		Risk:   risk.Safe,
	}}
}

// groupReadCommand menjadikan satu berkas cadangan bisa dibaca anggota grup pgbackup saja.
func groupReadCommand(path string) run.Command {
	return run.Command{
		Title: "Atur izin " + filepath.Base(path), Argv: []string{"chmod", "0640", path}, NeedsRoot: true,
		Explain: []run.Line{{Token: "chmod 0640", Meaning: "postgres bisa menulis, grup " + BackupGroup + " bisa membaca, user lain tidak bisa apa-apa"}},
		Effect:  "Anggota grup " + BackupGroup + " bisa menyalin berkas ini tanpa sudo.",
		Risk:    risk.Safe,
	}
}

// AccessPlan memasukkan user ke grup pgbackup dan merapikan izin direktori serta berkas cadangan
// yang sudah ada, supaya user itu bisa melihat dan menyalin cadangan tanpa sudo.
// username kosong (ubt berjalan sebagai root) melewati langkah usermod.
func AccessPlan(dir, username string) run.Plan {
	steps := ensureDirCommands(dir)
	if username != "" && username != "root" {
		steps = append(steps, run.Command{
			Title: "Tambahkan " + username + " ke grup " + BackupGroup, Argv: []string{"usermod", "-aG", BackupGroup, username}, NeedsRoot: true,
			Explain: []run.Line{
				{Token: "usermod -aG " + BackupGroup, Meaning: "tambahkan ke grup; -a menjaga grup lain user ini tetap ada"},
				{Token: username, Meaning: "user yang akan bisa membaca berkas cadangan"},
			},
			Effect: "Berlaku setelah " + username + " keluar lalu login lagi (atau menjalankan: newgrp " + BackupGroup + ").",
			Safer:  "Masukkan hanya orang yang memang boleh melihat seluruh isi database: berkas cadangan berisi semua data dan hash password role.",
			Risk:   risk.Caution,
		})
	}
	steps = append(steps, run.Command{
		Title: "Rapikan izin berkas cadangan yang sudah ada",
		Argv: []string{"find", dir, "-maxdepth", "1", "-type", "f", "(", "-name", "*.dump", "-o", "-name", "*.sql", ")",
			"-exec", "chown", SuperUser + ":" + BackupGroup, "{}", "+", "-exec", "chmod", "0640", "{}", "+"},
		NeedsRoot: true,
		Explain: []run.Line{
			{Token: "find " + dir + " -maxdepth 1", Meaning: "hanya berkas langsung di direktori cadangan, tidak masuk subdirektori"},
			{Token: "-name *.dump -o -name *.sql", Meaning: "hanya berkas cadangan"},
			{Token: "chown postgres:" + BackupGroup + " … chmod 0640", Meaning: "cadangan lama (dulu 0600) jadi bisa dibaca grup " + BackupGroup},
		},
		Effect: "Cadangan lama ikut bisa dibaca anggota grup " + BackupGroup + "; user lain tetap tidak bisa.",
		Risk:   risk.Caution,
	})
	return run.Plan{Title: "Atur akses grup " + BackupGroup, Steps: steps}
}

// CopyToHomePlan menyalin satu berkas cadangan ke direktori home user, milik user itu sendiri,
// supaya mudah diunduh dengan scp/rsync atau disalin ke penyimpanan lain.
func CopyToHomePlan(f BackupFile, home, username, group string) run.Plan {
	dst := filepath.Join(home, run.FileName(f.Name))
	return run.Single(run.Command{
		Title: "Salin " + f.Name + " ke " + home, Argv: []string{"install", "-m", "0600", "-o", username, "-g", group, f.Path, dst}, NeedsRoot: true,
		Explain: []run.Line{
			{Token: "install -m 0600", Meaning: "salin berkas dengan izin hanya-pemilik — isinya tetap rahasia"},
			{Token: "-o " + username + " -g " + group, Meaning: "salinannya milik " + username + ", jadi bisa diunduh tanpa sudo"},
			{Token: dst, Meaning: "tujuan salinan; berkas dengan nama sama ditimpa"},
		},
		Effect: "Unduh dari laptop dengan: scp SERVER:" + dst + " .",
		Safer:  "Hapus salinan di home setelah dipindah ke penyimpanan lain, supaya tidak ada salinan rahasia tercecer.",
		Risk:   risk.Safe,
	})
}

// BackupPlan membuat cadangan satu database.
func (c Client) BackupPlan(db, dir, file, format string) run.Plan {
	path := filepath.Join(dir, file)
	argv := []string{"pg_dump"}
	explain := []run.Line{
		{Token: "runuser -u postgres --", Meaning: "jalankan sebagai user sistem postgres supaya berhak membaca seluruh isi database"},
		{Token: "pg_dump", Meaning: "salin isi satu database ke berkas; server tetap melayani aplikasi selama proses ini"},
	}
	if format == FormatCustom {
		argv = append(argv, "-F", "c")
		explain = append(explain, run.Line{Token: "-F c", Meaning: "format custom: terkompres, dan saat dipulihkan bisa dipilih tabel tertentu saja"})
	} else {
		explain = append(explain, run.Line{Token: "(format teks)", Meaning: "berkas .sql berisi perintah SQL biasa yang bisa dibuka dengan editor"})
	}
	if c.Port != 0 {
		argv = append(argv, "-p", strconv.Itoa(c.Port))
	}
	argv = append(argv, "-f", path, db)
	explain = append(explain,
		run.Line{Token: "-f " + path, Meaning: "berkas tujuan"},
		run.Line{Token: db, Meaning: "database yang dicadangkan"})

	dump := cmd("Cadangkan database "+db, risk.Caution,
		"Hasilnya berkas "+path+" milik user postgres. Isi cadangan konsisten pada satu titik waktu, jadi aman diambil saat aplikasi berjalan. "+
			"Role & password TIDAK ikut tercadang — pakai cadangan role terpisah untuk itu.",
		explain, asPostgres(argv...))
	dump.Safer = "Salin berkas cadangan ke server/penyimpanan lain: cadangan yang hanya ada di server yang sama ikut hilang bila servernya rusak."
	steps := append(ensureDirCommands(dir), dump, groupReadCommand(path))
	return run.Plan{Title: "Cadangkan database " + db, Steps: steps}
}

// BackupRolesPlan mencadangkan role & password (yang tidak ikut di pg_dump per database).
func (c Client) BackupRolesPlan(dir string, now time.Time) run.Plan {
	path := filepath.Join(dir, "roles-"+now.Format("2006-01-02-1504")+".sql")
	argv := []string{"pg_dumpall", "--globals-only"}
	if c.Port != 0 {
		argv = append(argv, "-p", strconv.Itoa(c.Port))
	}
	argv = append(argv, "-f", path)
	dump := cmd("Cadangkan role & hak akses", risk.Caution,
		"Berkas ini berisi definisi role beserta hash password-nya — perlakukan seperti berkas rahasia. Hanya postgres dan anggota grup "+BackupGroup+" yang bisa membacanya.",
		[]run.Line{
			{Token: "pg_dumpall --globals-only", Meaning: "cadangkan hal yang berlaku untuk seluruh cluster: role, password, tablespace — tanpa isi database"},
			{Token: "-f " + path, Meaning: "berkas tujuan"},
		}, asPostgres(argv...))
	steps := append(ensureDirCommands(dir), dump, groupReadCommand(path))
	return run.Plan{Title: "Cadangkan role & hak akses", Steps: steps}
}

// RestorePlan memulihkan cadangan ke sebuah database.
// dropFirst menghapus objek yang ada lebih dulu (--clean), supaya hasilnya persis seperti cadangan.
func (c Client) RestorePlan(file, db string, custom, dropFirst bool) run.Plan {
	var argv []string
	explain := []run.Line{{Token: "runuser -u postgres --", Meaning: "jalankan sebagai user sistem postgres"}}
	if custom {
		argv = []string{"pg_restore", "-d", db}
		explain = append(explain,
			run.Line{Token: "pg_restore -d " + db, Meaning: "tuangkan isi cadangan format custom ke database " + db},
			run.Line{Token: "--single-transaction", Meaning: "semua atau tidak sama sekali: bila ada yang gagal, database kembali seperti semula"})
		argv = append(argv, "--single-transaction")
		if dropFirst {
			argv = append(argv, "--clean", "--if-exists")
			explain = append(explain, run.Line{Token: "--clean --if-exists", Meaning: "hapus dulu tabel/objek yang namanya sama sebelum dituangkan ulang"})
		}
	} else {
		argv = []string{"psql", "-X", "-v", "ON_ERROR_STOP=1", "--single-transaction", "-d", db}
		explain = append(explain,
			run.Line{Token: "psql -f …", Meaning: "jalankan berkas .sql berisi perintah pembentuk tabel & isinya"},
			run.Line{Token: "ON_ERROR_STOP=1", Meaning: "berhenti di error pertama, bukan melanjutkan dengan data setengah jadi"})
	}
	if c.Port != 0 {
		argv = append(argv, "-p", strconv.Itoa(c.Port))
	}
	if custom {
		argv = append(argv, file)
	} else {
		argv = append(argv, "-f", file)
	}
	explain = append(explain, run.Line{Token: file, Meaning: "berkas cadangan sumber"})

	lvl, effect := risk.Caution, "Isi cadangan ditambahkan ke database "+db+"."
	if dropFirst {
		lvl = risk.Dangerous
		effect = "Tabel di " + db + " yang namanya sama dengan isi cadangan DIHAPUS lalu dibuat ulang dari cadangan. Data yang masuk setelah cadangan dibuat akan hilang."
	}
	out := cmd("Pulihkan "+filepath.Base(file)+" ke "+db, lvl, effect, explain, asPostgres(argv...))
	out.Safer = "Pulihkan ke database baru yang kosong dulu (mis. " + db + "_uji), periksa isinya, baru pakai untuk menggantikan yang asli."
	return run.Single(out)
}

// StagedName adalah nama salinan berkas luar di direktori cadangan: namaasli-2026-12-13-101500.dump.
func StagedName(src string, now time.Time) string {
	base := run.FileName(src)
	ext := filepath.Ext(base)
	if ext == "" {
		ext = ".dump"
	}
	return strings.TrimSuffix(base, filepath.Ext(base)) + "-" + now.Format("2006-01-02-150405") + ext
}

// RestoreFilePlan memulihkan berkas dari mana saja (mis. hasil scp di home). User postgres biasanya
// tidak bisa membaca /home/*, jadi berkas di luar direktori cadangan disalin dulu ke sana
// (milik postgres:pgbackup, 0640) lalu dipulihkan dari salinan itu.
func (c Client) RestoreFilePlan(src, dir, db string, custom, dropFirst bool, now time.Time) run.Plan {
	src = filepath.Clean(src)
	if filepath.Dir(src) == filepath.Clean(dir) {
		return c.RestorePlan(src, db, custom, dropFirst)
	}
	staged := filepath.Join(dir, StagedName(src, now))
	stage := run.Command{
		Title: "Salin " + filepath.Base(src) + " ke direktori cadangan",
		Argv:  []string{"install", "-m", "0640", "-o", SuperUser, "-g", BackupGroup, src, staged}, NeedsRoot: true,
		Explain: []run.Line{
			{Token: src, Meaning: "berkas sumber; user postgres biasanya tidak boleh membaca isi /home, jadi tidak dipakai langsung"},
			{Token: "-o postgres -g " + BackupGroup + " -m 0640", Meaning: "salinannya bisa dibaca pg_restore/psql dan anggota grup " + BackupGroup},
			{Token: staged, Meaning: "salinan; tetap ada setelah pemulihan sehingga muncul di daftar cadangan"},
		},
		Effect: "Berkas asli tidak diubah.",
		Risk:   risk.Safe,
	}
	restore := c.RestorePlan(staged, db, custom, dropFirst)
	steps := append(ensureDirCommands(dir), stage)
	steps = append(steps, restore.Steps...)
	return run.Plan{Title: restore.Title, Steps: steps}
}

// BackupSchedule adalah isi wizard cadangan otomatis.
type BackupSchedule struct {
	Databases []string
	Dir       string
	KeepDays  int
	Hour      int
}

// Script merender isi script cadangan otomatis.
func (s BackupSchedule) Script() string {
	var b strings.Builder
	b.WriteString(`#!/bin/bash
# Dibuat oleh ubt — cadangan otomatis PostgreSQL.
# Dijalankan sebagai user postgres lewat jadwal di /etc/cron.d.
# Berkas dibuat 0640 dan ikut grup ` + BackupGroup + ` (direktori setgid): anggota grup bisa membaca, user lain tidak.
set -euo pipefail
umask 027

DIR=` + run.QuoteShell(s.Dir) + `
KEEP=` + strconv.Itoa(s.KeepDays) + `
STAMP=$(date +%Y-%m-%d-%H%M)

mkdir -p "$DIR"
`)
	for _, db := range s.Databases {
		q := run.QuoteShell(db)
		b.WriteString("pg_dump -F c -f \"$DIR/" + run.FileName(db) + "-$STAMP.dump\" " + q + "\n")
	}
	b.WriteString(`pg_dumpall --globals-only -f "$DIR/roles-$STAMP.sql"

# Buang cadangan yang lebih tua dari $KEEP hari.
find "$DIR" -maxdepth 1 -name '*.dump' -mtime +$KEEP -delete
find "$DIR" -maxdepth 1 -name 'roles-*.sql' -mtime +$KEEP -delete

echo "cadangan selesai: $(ls -1 "$DIR" | wc -l) berkas di $DIR"
`)
	return b.String()
}

// PrepareCommands menyiapkan grup & direktori cadangan sebelum jadwal pertama berjalan:
// user postgres tidak berhak membuat direktori di /var/backups sendiri.
func (s BackupSchedule) PrepareCommands() []run.Command { return ensureDirCommands(s.Dir) }

// ScriptCommand menulis script cadangan otomatis.
func (s BackupSchedule) ScriptCommand() run.Command {
	return run.Command{
		Title: "Tulis script cadangan " + BackupScriptPath, Argv: []string{"install", "-m", "0755", "/dev/stdin", BackupScriptPath}, NeedsRoot: true,
		Stdin: s.Script(), StdinLabel: fmt.Sprintf("(script bash, %d database)", len(s.Databases)),
		Explain: []run.Line{
			{Token: "install -m 0755", Meaning: "tulis script dan jadikan bisa dijalankan"},
			{Token: BackupScriptPath, Meaning: "script yang nanti dipanggil jadwal; bisa juga dijalankan manual untuk menguji"},
		},
		Effect: "Script belum berjalan; langkah berikutnya memasang jadwalnya.",
		Risk:   risk.Caution,
	}
}
