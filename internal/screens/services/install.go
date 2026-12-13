package services

import (
	"errors"
	"os"
	"os/user"
	"strings"

	"github.com/arif-rachim/ubuntu-tool/internal/risk"
	"github.com/arif-rachim/ubuntu-tool/internal/run"
	"github.com/arif-rachim/ubuntu-tool/internal/sys/systemd"
	"github.com/arif-rachim/ubuntu-tool/internal/sys/users"
	"github.com/arif-rachim/ubuntu-tool/internal/ui/ask"
)

// Nilai khusus pertanyaan user.
const (
	userNew  = "@baru"
	userRoot = "root"
)

// loginUser adalah user yang memakai ubt (user asli bila dijalankan lewat sudo).
func loginUser() string {
	if name := os.Getenv("SUDO_USER"); name != "" && os.Geteuid() == 0 {
		return name
	}
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return ""
}

// systemUserName membuat nama user sistem dari nama service: toko.api → toko-api.
func systemUserName(service string) string {
	n := strings.NewReplacer(".", "-", "_", "-").Replace(strings.TrimSuffix(service, ".service"))
	if len(n) > 32 {
		n = n[:32]
	}
	return n
}

func validServiceNameWarn(s string) error {
	if err := systemd.ValidServiceName(s); err != nil {
		return err
	}
	if systemd.UnitExists(strings.TrimSpace(s)) {
		return ask.Warn(strings.TrimSpace(s) + ".service sudah ada di " + systemd.AdminUnitDir + " dan akan ditimpa")
	}
	return nil
}

func validExistingUser(s string) error {
	s = strings.TrimSpace(s)
	if !users.ValidUsername(s) {
		return errors.New("nama user tidak valid")
	}
	if _, err := user.Lookup(s); err != nil {
		return errors.New("user " + s + " belum ada; pilih \"buat user khusus\" atau buat dulu di menu User & SSH")
	}
	return nil
}

func validEnvList(s string) error {
	for _, kv := range splitList(s) {
		if err := systemd.ValidEnv(kv); err != nil {
			return err
		}
	}
	return nil
}

func splitList(s string) []string {
	var out []string
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// InstallForm adalah wizard pasang service baru.
func InstallForm() ask.Form {
	userOpts := []ask.Option{
		{Value: userNew, Label: "Buat user khusus (namanya sama dengan service)", Recommended: true,
			Description: "Paling aman: bila aplikasinya dibobol, penyerang tidak mendapat akses ke user lain atau root."},
	}
	if me := loginUser(); me != "" && me != "root" {
		userOpts = append(userOpts, ask.Option{Value: me, Label: me + " (user kamu)",
			Description: "Praktis bila aplikasinya ada di home-mu, tetapi aplikasi bisa membaca semua berkasmu."})
	}
	userOpts = append(userOpts, ask.Option{Value: userRoot, Label: "root", Risk: risk.Caution,
		Description: "Hanya bila benar-benar perlu (mis. membuka port di bawah 1024 tanpa reverse proxy)."})

	return ask.Form{ID: "service-new", Title: "Pasang service baru", Questions: []ask.Question{
		{ID: "name", Header: "Nama", Kind: ask.Text, Prompt: "Nama service?", Placeholder: "toko-api", Validate: validServiceNameWarn,
			Help: "Dipakai di semua perintah: systemctl restart NAMA, journalctl -u NAMA. File unitnya " + systemd.AdminUnitDir + "/NAMA.service."},
		{ID: "desc", Header: "Deskripsi", Kind: ask.Text, Optional: true, Prompt: "Deskripsi singkat?", Placeholder: "API toko online"},
		{ID: "command", Header: "Command", Kind: ask.Text, Prompt: "Command untuk menjalankan aplikasinya?", Placeholder: "/usr/bin/node /srv/toko/server.js",
			Validate: systemd.ValidCommand,
			Help: "Command yang sama dengan yang kamu ketik di terminal, tetapi program pertamanya ditulis dengan path lengkap " +
				"(ubt melengkapinya bila programnya ada di PATH, mis. node → /usr/bin/node). Jangan pakai &, nohup, atau screen: systemd yang menjaga prosesnya. " +
				"Untuk virtualenv Python pakai path python di dalamnya, mis. /srv/bot/.venv/bin/python main.py."},
		{ID: "workdir", Header: "Folder", Kind: ask.Text, Optional: true, Prompt: "Folder kerja (folder aplikasinya)?", Placeholder: "/srv/toko",
			Validate: systemd.ValidAbsDir,
			Help:     "Path relatif di command (mis. server.js, .env) dibaca dari folder ini. Pastikan user yang menjalankan service bisa membacanya."},
		{ID: "user", Header: "User", Kind: ask.Single, Options: userOpts, Other: true, Validate: validExistingUser,
			Prompt: "Dijalankan sebagai user siapa?",
			Help:   "Service tanpa User= berjalan sebagai root. Untuk aplikasi web, pakai user khusus."},
		{ID: "env", Header: "Env", Kind: ask.Text, Optional: true, Prompt: "Environment (NAMA=nilai, pisahkan koma)?", Placeholder: "PORT=3000, NODE_ENV=production",
			Validate: validEnvList,
			Help:     "Isi file unit bisa dibaca semua user di server: simpan password/API key di berkas .env (pertanyaan berikutnya), jangan di sini."},
		{ID: "envfile", Header: "File env", Kind: ask.Text, Optional: true, Prompt: "Berkas .env (opsional)?", Placeholder: "/srv/toko/.env",
			Validate: systemd.ValidAbsDir,
			Help:     "Format NAMA=nilai per baris. Beri izin 0600/0640 supaya rahasianya tidak terbaca user lain."},
		{ID: "restart", Header: "Restart", Kind: ask.Single, Prompt: "Bila aplikasinya berhenti atau crash?", Options: []ask.Option{
			{Value: "on-failure", Label: "Jalankan lagi bila crash (on-failure)", Recommended: true, Description: "Tidak dijalankan ulang bila berhenti dengan normal (exit 0)."},
			{Value: "always", Label: "Selalu jalankan lagi (always)", Description: "Untuk aplikasi yang harus selalu hidup, termasuk yang keluar dengan normal."},
			{Value: "no", Label: "Jangan (no)", Description: "Untuk tugas sekali jalan."},
		}},
		{ID: "start", Header: "Jalankan", Kind: ask.Confirm, Default: []string{ask.ValueYes}, Prompt: "Jalankan sekarang juga?",
			Options: []ask.Option{
				{Label: "Ya, jalankan sekarang dan setiap boot", Recommended: true},
				{Label: "Tidak, hanya nyalakan saat boot berikutnya"},
			}},
	}}
}

// SpecFromAnswers mengubah jawaban wizard menjadi ServiceSpec.
func SpecFromAnswers(a ask.Answers) (systemd.ServiceSpec, error) {
	name := strings.TrimSuffix(strings.TrimSpace(a["name"].Value()), ".service")
	cmd, err := systemd.ResolveCommand(a["command"].Value())
	if err != nil {
		return systemd.ServiceSpec{}, err
	}
	s := systemd.ServiceSpec{
		Name: name, Description: strings.TrimSpace(a["desc"].Value()), Command: cmd,
		WorkDir: strings.TrimSpace(a["workdir"].Value()), Env: splitList(a["env"].Value()),
		EnvFile: strings.TrimSpace(a["envfile"].Value()), Restart: a["restart"].Value(), Start: a["start"].Yes(),
	}
	switch u := strings.TrimSpace(a["user"].Value()); u {
	case userNew:
		s.User = systemUserName(name)
		_, err := user.Lookup(s.User)
		s.CreateUser = err != nil // sudah ada (mis. pasang ulang) → pakai saja
	case "", userRoot:
	default:
		s.User = u
	}
	return s, nil
}

// installPlan membangun plan dari jawaban wizard.
func installPlan(a ask.Answers) (run.Plan, error) {
	s, err := SpecFromAnswers(a)
	if err != nil {
		return run.Plan{}, err
	}
	return systemd.InstallPlan(s, systemd.UnitExists(s.Name)), nil
}
