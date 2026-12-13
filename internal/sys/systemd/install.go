package systemd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/arif-rachim/ubuntu-tool/internal/risk"
	"github.com/arif-rachim/ubuntu-tool/internal/run"
)

// AdminUnitDir adalah tempat unit buatan admin. Unit paket ada di /usr/lib/systemd/system;
// file dengan nama sama di sini MENGGANTIKAN unit paket, jadi nama yang bentrok ditolak.
const AdminUnitDir = "/etc/systemd/system"

// packageUnitDirs adalah lokasi unit yang dipasang paket apt.
var packageUnitDirs = []string{"/usr/lib/systemd/system", "/lib/systemd/system"}

// ServiceSpec adalah isian wizard "pasang service baru".
type ServiceSpec struct {
	Name        string   // tanpa akhiran .service
	Description string   //
	Command     string   // command lengkap; program pertama berupa path absolut
	User        string   // user yang menjalankan; kosong = root
	CreateUser  bool     // buat user sistem khusus lebih dulu
	WorkDir     string   // folder kerja (biasanya folder aplikasi)
	Env         []string // NAMA=nilai
	EnvFile     string   // berkas .env opsional
	Restart     string   // on-failure, always, no
	Start       bool     // jalankan sekarang juga (enable --now), bukan hanya saat boot
}

// Unit adalah nama unit lengkap.
func (s ServiceSpec) Unit() string { return s.Name + ".service" }

// Path adalah lokasi file unit.
func (s ServiceSpec) Path() string { return filepath.Join(AdminUnitDir, s.Unit()) }

var serviceNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,62}$`)

// ValidServiceName memeriksa nama service baru: huruf kecil, angka, - _ . dan tidak bentrok dengan
// unit dari paket (file di /etc/systemd/system akan menimpa unit paket itu).
func ValidServiceName(s string) error {
	s = strings.TrimSuffix(strings.TrimSpace(s), ".service")
	if !serviceNameRe.MatchString(s) {
		return errors.New("pakai huruf kecil, angka, dan - _ . saja, mis. toko-api")
	}
	for _, dir := range packageUnitDirs {
		if _, err := os.Stat(filepath.Join(dir, s+".service")); err == nil {
			return fmt.Errorf("%s.service sudah ada dari paket sistem; pilih nama lain supaya tidak menimpanya", s)
		}
	}
	return nil
}

// UnitExists melaporkan apakah unit buatan admin dengan nama ini sudah ada.
func UnitExists(name string) bool {
	_, err := os.Stat(filepath.Join(AdminUnitDir, strings.TrimSuffix(name, ".service")+".service"))
	return err == nil
}

// ResolveCommand memastikan program pertama berupa path absolut. "node server.js" menjadi
// "/usr/bin/node server.js" bila node ditemukan di PATH; systemd tidak memakai PATH dari .bashrc.
func ResolveCommand(cmd string) (string, error) {
	cmd = strings.TrimSpace(cmd)
	if strings.ContainsAny(cmd, "\n\r") {
		return "", errors.New("command harus satu baris")
	}
	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return "", errors.New("command wajib diisi, mis. /usr/bin/node server.js")
	}
	prog := fields[0]
	if strings.HasPrefix(prog, "/") {
		return cmd, nil
	}
	if strings.HasPrefix(prog, ".") {
		return "", errors.New("pakai path lengkap untuk program, mis. /srv/app/start.sh (folder kerja diisi terpisah)")
	}
	full, err := exec.LookPath(prog)
	if err != nil || !filepath.IsAbs(full) {
		return "", fmt.Errorf("%s tidak ditemukan; tulis path lengkapnya, mis. /usr/local/bin/%s", prog, prog)
	}
	return full + strings.TrimPrefix(cmd, prog), nil
}

// ValidCommand adalah validator form untuk command.
func ValidCommand(s string) error {
	_, err := ResolveCommand(s)
	return err
}

var envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidEnv memeriksa satu NAMA=nilai.
func ValidEnv(s string) error {
	name, _, ok := strings.Cut(strings.TrimSpace(s), "=")
	if !ok || !envNameRe.MatchString(name) {
		return errors.New("format NAMA=nilai, mis. PORT=3000")
	}
	if strings.ContainsAny(s, "\n\r") {
		return errors.New("nilai harus satu baris")
	}
	return nil
}

// ValidAbsDir memeriksa path folder/berkas: harus absolut dan satu baris.
func ValidAbsDir(s string) error {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if !strings.HasPrefix(s, "/") || strings.ContainsAny(s, "\n\r") {
		return errors.New("tulis path lengkap, mis. /srv/toko")
	}
	return nil
}

// escapeSpec menggandakan % karena systemd memakainya untuk specifier (%h, %n, …).
func escapeSpec(s string) string { return strings.ReplaceAll(s, "%", "%%") }

// quoteEnv mengutip satu NAMA=nilai untuk baris Environment=.
func quoteEnv(kv string) string {
	kv = escapeSpec(kv)
	kv = strings.ReplaceAll(kv, `\`, `\\`)
	kv = strings.ReplaceAll(kv, `"`, `\"`)
	return `"` + kv + `"`
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// UnitFile merender isi file unit.
func (s ServiceSpec) UnitFile() string {
	var b strings.Builder
	desc := oneLine(s.Description)
	if desc == "" {
		desc = s.Name
	}
	restart := s.Restart
	if restart == "" {
		restart = "on-failure"
	}
	b.WriteString("# Dibuat oleh ubt. Ubah lalu jalankan: sudo systemctl daemon-reload && sudo systemctl restart " + s.Unit() + "\n")
	b.WriteString("[Unit]\nDescription=" + escapeSpec(desc) + "\n")
	b.WriteString("After=network-online.target\nWants=network-online.target\n\n")
	b.WriteString("[Service]\nType=simple\n")
	if s.User != "" && s.User != "root" {
		b.WriteString("User=" + s.User + "\n")
	}
	if s.WorkDir != "" {
		b.WriteString("WorkingDirectory=" + escapeSpec(oneLine(s.WorkDir)) + "\n")
	}
	for _, kv := range s.Env {
		if kv = strings.TrimSpace(kv); kv != "" {
			b.WriteString("Environment=" + quoteEnv(kv) + "\n")
		}
	}
	if s.EnvFile != "" {
		b.WriteString("EnvironmentFile=" + escapeSpec(oneLine(s.EnvFile)) + "\n")
	}
	b.WriteString("ExecStart=" + escapeSpec(oneLine(s.Command)) + "\n")
	b.WriteString("Restart=" + restart + "\n")
	if restart != "no" {
		b.WriteString("RestartSec=5\n")
	}
	b.WriteString("NoNewPrivileges=true\n\n")
	b.WriteString("[Install]\nWantedBy=multi-user.target\n")
	return b.String()
}

// InstallPlan memasang service baru: (buat user) → tulis unit → daemon-reload → verifikasi → enable.
func InstallPlan(s ServiceSpec, overwrite bool) run.Plan {
	var steps []run.Command
	if s.CreateUser && s.User != "" && s.User != "root" {
		steps = append(steps, run.Command{
			Title: "Buat user sistem " + s.User, Argv: []string{"useradd", "--system", "--no-create-home", "--shell", "/usr/sbin/nologin", s.User}, NeedsRoot: true,
			Explain: []run.Line{
				{Token: "useradd --system", Meaning: "user khusus untuk menjalankan aplikasi, bukan untuk login orang"},
				{Token: "--shell /usr/sbin/nologin", Meaning: "tidak bisa dipakai login lewat SSH"},
				{Token: s.User, Meaning: "nama user"},
			},
			Effect: "Bila aplikasi dibobol, penyerang hanya mendapat hak user ini, bukan root. Pastikan folder aplikasi bisa dibaca user ini.",
			Risk:   risk.Caution,
		})
	}
	write := run.Command{
		Title: "Tulis " + s.Path(), Argv: []string{"install", "-m", "0644", "/dev/stdin", s.Path()}, NeedsRoot: true,
		Stdin: s.UnitFile(), StdinLabel: "(unit service)",
		Explain: []run.Line{
			{Token: "install -m 0644 /dev/stdin", Meaning: "tulis file unit dari isi di bawah; hanya root yang bisa mengubahnya"},
			{Token: s.Path(), Meaning: "lokasi unit buatan admin"},
		},
		Effect: "File unit tersimpan; service belum berjalan sampai langkah terakhir.",
		Risk:   risk.Caution,
	}
	if overwrite {
		write.Risk = risk.Dangerous
		write.Effect = s.Path() + " SUDAH ADA dan akan ditimpa. Service yang sedang berjalan memakai versi lama sampai di-restart."
	}
	steps = append(steps, write, run.Command{
		Title: "Muat ulang systemd", Argv: []string{"systemctl", "daemon-reload"}, NeedsRoot: true,
		Explain: []run.Line{{Token: "daemon-reload", Meaning: "baca ulang file unit yang baru ditulis"}},
		Risk:    risk.Safe,
	})
	enable := run.Command{Title: "Nyalakan saat boot", Argv: []string{"systemctl", "enable", s.Unit()}, NeedsRoot: true,
		Explain: []run.Line{{Token: "systemctl enable", Meaning: "nyalakan otomatis setiap server boot"}},
		Effect:  "Service belum dijalankan sekarang; jalankan dengan: sudo systemctl start " + s.Unit(),
		Risk:    risk.Caution}
	if s.Start {
		enable = run.Command{Title: "Jalankan sekarang & saat boot", Argv: []string{"systemctl", "enable", "--now", s.Unit()}, NeedsRoot: true,
			Explain: []run.Line{{Token: "enable --now", Meaning: "jalankan sekarang dan setiap server boot"}},
			Effect:  "Service berjalan. Lihat hasilnya: journalctl -u " + s.Unit() + " -f",
			Risk:    risk.Caution}
	}
	steps = append(steps, enable)
	return run.Plan{
		Title: "Pasang service " + s.Unit(),
		Steps: steps,
		Check: &run.Command{Title: "Validasi unit", Argv: []string{"systemd-analyze", "verify", s.Path()},
			Explain: []run.Line{{Token: "systemd-analyze verify", Meaning: "periksa kesalahan penulisan unit dan program yang tidak ditemukan sebelum diaktifkan"}}},
	}
}

// Removable melaporkan apakah unit boleh dihapus lewat ubt: hanya unit buatan admin di
// /etc/systemd/system. Unit paket dihapus dengan menghapus paketnya.
func Removable(fragment string) (bool, string) {
	switch {
	case fragment == "":
		return false, "file unitnya tidak diketahui"
	case filepath.Dir(fragment) != AdminUnitDir:
		return false, "unit ini dari paket atau sistem (" + fragment + "); hapus paketnya lewat menu Paket"
	}
	return true, ""
}

// RemovePlan menghapus service buatan admin: hentikan & matikan, cadangkan file unit, hapus, daemon-reload.
func RemovePlan(unit, fragment string, now time.Time) (run.Plan, error) {
	if ok, why := Removable(fragment); !ok {
		return run.Plan{}, errors.New(why)
	}
	backup := fragment + ".ubt-bak-" + now.Format("20060102-150405")
	crit := Critical(unit)
	stopRisk := risk.Caution
	effect := "Service berhenti sekarang dan tidak menyala lagi saat boot."
	if crit != "" {
		stopRisk = risk.Dangerous
		effect += " Risiko: " + crit + "."
	}
	return run.Plan{
		Title: "Hapus service " + unit,
		Steps: []run.Command{
			{Title: "Hentikan & matikan " + unit, Argv: []string{"systemctl", "disable", "--now", unit}, NeedsRoot: true,
				Explain: []run.Line{{Token: "disable --now", Meaning: "hentikan sekarang dan jangan nyalakan saat boot"}},
				Effect:  effect, Risk: stopRisk},
			{Title: "Cadangkan file unit", Argv: []string{"cp", "-a", fragment, backup}, NeedsRoot: true,
				Explain: []run.Line{{Token: backup, Meaning: "salinan untuk mengembalikan service ini; systemd mengabaikan berkas berakhiran .ubt-bak-…"}},
				Effect:  "Kembalikan dengan: sudo mv " + backup + " " + fragment + " && sudo systemctl daemon-reload",
				Risk:    risk.Safe},
			{Title: "Hapus file unit", Argv: []string{"rm", "-f", fragment}, NeedsRoot: true,
				Explain: []run.Line{{Token: "rm -f " + fragment, Meaning: "hapus definisi service; program dan data aplikasinya TIDAK ikut dihapus"}},
				Effect:  "Service hilang dari daftar setelah daemon-reload.",
				Safer:   "Bila mungkin dipakai lagi, cukup matikan (disable) saja tanpa menghapus.",
				Risk:    risk.Dangerous},
			{Title: "Muat ulang systemd", Argv: []string{"systemctl", "daemon-reload"}, NeedsRoot: true,
				Explain: []run.Line{{Token: "daemon-reload", Meaning: "lupakan unit yang sudah dihapus"}},
				Risk:    risk.Safe},
		},
	}, nil
}
