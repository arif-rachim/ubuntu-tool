package systemd

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/arif-rachim/ubuntu-tool/internal/risk"
	"github.com/arif-rachim/ubuntu-tool/internal/run"
)

func TestUnitFile(t *testing.T) {
	s := ServiceSpec{Name: "toko-api", Description: "API toko\nbaris kedua", Command: "/usr/bin/node /srv/toko/server.js --diskon 50%",
		User: "toko-api", WorkDir: "/srv/toko", Env: []string{"PORT=3000", `PESAN=halo "dunia"`}, EnvFile: "/srv/toko/.env", Restart: "on-failure"}
	got := s.UnitFile()
	for _, want := range []string{
		"Description=API toko baris kedua\n",
		"User=toko-api\n",
		"WorkingDirectory=/srv/toko\n",
		"Environment=\"PORT=3000\"\n",
		`Environment="PESAN=halo \"dunia\""` + "\n",
		"EnvironmentFile=/srv/toko/.env\n",
		"ExecStart=/usr/bin/node /srv/toko/server.js --diskon 50%%\n",
		"Restart=on-failure\nRestartSec=5\n",
		"WantedBy=multi-user.target\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("unit tidak memuat %q:\n%s", want, got)
		}
	}
	if strings.Count(got, "\n[") != 3 { // [Unit], [Service], [Install] — deskripsi bergaris dua tidak boleh membuat bagian baru
		t.Errorf("struktur unit rusak:\n%s", got)
	}
	if root := (ServiceSpec{Name: "x", Command: "/bin/true", User: "root"}).UnitFile(); strings.Contains(root, "User=") {
		t.Errorf("root tidak perlu User=:\n%s", root)
	}
}

func TestInstallPlan(t *testing.T) {
	s := ServiceSpec{Name: "toko-api", Command: "/usr/bin/node server.js", User: "toko-api", CreateUser: true, Start: true}
	p := InstallPlan(s, false)
	var lines []string
	for _, st := range p.Sequence() {
		lines = append(lines, strings.Join(st.Command.Argv, " "))
	}
	want := []string{
		"useradd --system --no-create-home --shell /usr/sbin/nologin toko-api",
		"install -m 0644 /dev/stdin /etc/systemd/system/toko-api.service",
		"systemctl daemon-reload",
		"systemd-analyze verify /etc/systemd/system/toko-api.service",
		"systemctl enable --now toko-api.service",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("langkah:\n%s", strings.Join(lines, "\n"))
	}
	if p.Risk() >= risk.Dangerous {
		t.Errorf("pasang baru tidak perlu ditandai berbahaya: %d", p.Risk())
	}
	if InstallPlan(s, true).Risk() != risk.Dangerous {
		t.Error("menimpa unit yang sudah ada harus berbahaya")
	}
	if last := InstallPlan(ServiceSpec{Name: "x", Command: "/bin/true"}, false).Steps; strings.Join(last[len(last)-1].Argv, " ") != "systemctl enable x.service" {
		t.Errorf("tanpa start = %v", last[len(last)-1].Argv)
	}
}

func TestValidServiceName(t *testing.T) {
	for _, bad := range []string{"", "Toko", "../etc", "a b", "x;rm", "-x"} {
		if ValidServiceName(bad) == nil {
			t.Errorf("%q seharusnya ditolak", bad)
		}
	}
	if err := ValidServiceName("toko-api"); err != nil {
		t.Errorf("toko-api ditolak: %v", err)
	}
}

func TestResolveCommand(t *testing.T) {
	if got, err := ResolveCommand("sh -c 'echo hi'"); err != nil || !strings.HasPrefix(got, "/") || !strings.HasSuffix(got, " -c 'echo hi'") {
		t.Errorf("sh = %q, %v", got, err)
	}
	for _, bad := range []string{"", "./start.sh", "program-yang-tidak-ada-xyz", "/bin/true\n/bin/false"} {
		if _, err := ResolveCommand(bad); err == nil {
			t.Errorf("%q seharusnya ditolak", bad)
		}
	}
}

func TestRemovePlan(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	if _, err := RemovePlan("nginx.service", "/usr/lib/systemd/system/nginx.service", now); err == nil {
		t.Error("unit paket tidak boleh dihapus lewat ubt")
	}
	if _, err := RemovePlan("x.service", "/etc/systemd/system/../../passwd", now); err == nil {
		t.Error("path di luar /etc/systemd/system harus ditolak")
	}
	p, err := RemovePlan("toko-api.service", "/etc/systemd/system/toko-api.service", now)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, st := range p.Steps {
		lines = append(lines, strings.Join(st.Argv, " "))
	}
	want := "systemctl disable --now toko-api.service\n" +
		"cp -a /etc/systemd/system/toko-api.service /etc/systemd/system/toko-api.service.ubt-bak-20261213-100000\n" +
		"rm -f /etc/systemd/system/toko-api.service\n" +
		"systemctl daemon-reload"
	if strings.Join(lines, "\n") != want || p.Risk() != risk.Dangerous {
		t.Errorf("hapus:\n%s", strings.Join(lines, "\n"))
	}
}

func TestListAllMemuatServiceBelumDimuat(t *testing.T) {
	f := &run.Fake{Responses: map[string]run.FakeResponse{
		run.JoinShell(ListArgs(false)):  {Stdout: `[{"unit":"ssh.service","load":"loaded","active":"active","sub":"running"}]`},
		run.JoinShell(FilesArgs(false)): {Stdout: `[{"unit_file":"ssh.service","state":"enabled"},{"unit_file":"redis-server.service","state":"disabled"},{"unit_file":"getty@.service","state":"enabled"}]`},
	}}
	units, err := ListAll(context.Background(), f, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(units) != 2 || units[1].Name != "redis-server.service" || units[1].FileState != "disabled" {
		t.Errorf("units = %+v", units)
	}
}
