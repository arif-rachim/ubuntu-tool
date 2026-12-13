package apps

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/arif-rachim/ubuntu-tool/internal/nav"
	"github.com/arif-rachim/ubuntu-tool/internal/screens/shared"
	sysapps "github.com/arif-rachim/ubuntu-tool/internal/sys/apps"
	"github.com/arif-rachim/ubuntu-tool/internal/testutil"
)

func sample() sysapps.Report {
	return sysapps.Report{Apps: []sysapps.App{
		{Kind: sysapps.KindDocker, Name: "shop-api-1", User: "node", Origin: "compose shop", Ports: []string{"127.0.0.1:3000→3000/tcp"},
			Details: []sysapps.Field{{Label: "Folder compose", Value: "/srv/shop"}, {Label: "User", Value: "node (user di dalam container)"}}},
		{Kind: sysapps.KindProcess, Name: "python3", User: "budi", Origin: "manual (tmux)", Ports: []string{"0.0.0.0:8000/tcp"},
			Details: []sysapps.Field{{Label: "Folder kerja", Value: "/home/budi/bot"}},
			Notes:   []sysapps.Note{{Warn: true, Text: "TIDAK jalan lagi setelah server reboot"}}},
	}, Gaps: []string{"jalankan sudo ubt apps"}}
}

func TestDaftarDanDetail(t *testing.T) {
	m := New(testEnv())
	m.Update(loadedMsg{owner: m, rep: sample()})
	view := ansi.Strip(m.View(140, 30))
	for _, want := range []string{"Peta aplikasi (2)", "⚠ 1 temuan", "shop-api-1", "compose shop", "manual (tmux)", "sudo ubt apps"} {
		if !strings.Contains(view, want) {
			t.Errorf("daftar tidak memuat %q:\n%s", want, view)
		}
	}

	// Cari berdasarkan isi detail (folder kerja), bukan hanya nama.
	for _, k := range []string{"/", "b", "o", "t", "enter"} {
		m.Update(testutil.Key(k))
	}
	if len(m.shown) != 1 || m.shown[0].Name != "python3" {
		t.Fatalf("filter 'bot' = %+v", m.shown)
	}

	_, cmd := m.Update(testutil.Key("enter"))
	d := testutil.Run(cmd)[0].(nav.PushMsg).Screen
	detail := ansi.Strip(d.View(120, 30))
	for _, want := range []string{"python3", "asal: manual (tmux)", "/home/budi/bot", "0.0.0.0:8000/tcp", "Temuan", "TIDAK jalan lagi"} {
		if !strings.Contains(detail, want) {
			t.Errorf("detail tidak memuat %q:\n%s", want, detail)
		}
	}
}

func TestDetailMemakaiUserLengkap(t *testing.T) {
	d := NewDetail(sample().Apps[0])
	view := ansi.Strip(d.View(120, 30))
	if !strings.Contains(view, "node (user di dalam container)") || strings.Count(view, "User ") != 1 {
		t.Errorf("baris user:\n%s", view)
	}
}

func testEnv() shared.Env { return shared.Env{ProcRoot: "/proc"} }
