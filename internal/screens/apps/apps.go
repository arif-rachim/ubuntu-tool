// Package apps adalah layar "Peta aplikasi": semua aplikasi yang berjalan di server dan asal-usulnya —
// folder compose / folder build, file unit systemd, paket apt, user yang menjalankan, port, dan data.
// Layar ini hanya membaca.
package apps

import (
	"context"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/arif-rachim/ubuntu-tool/internal/nav"
	"github.com/arif-rachim/ubuntu-tool/internal/screens/shared"
	sysapps "github.com/arif-rachim/ubuntu-tool/internal/sys/apps"
	sysdocker "github.com/arif-rachim/ubuntu-tool/internal/sys/docker"
	"github.com/arif-rachim/ubuntu-tool/internal/ui"
)

// Model adalah daftar aplikasi.
type Model struct {
	env    shared.Env
	docker sysdocker.Client
	rep    sysapps.Report
	shown  []sysapps.App
	table  ui.Table
	filter ui.Filter
	loaded bool
}

type loadedMsg struct {
	owner *Model
	rep   sysapps.Report
}

// New membuka layar peta aplikasi.
func New(env shared.Env) *Model {
	return NewWithDocker(env, sysdocker.NewClient())
}

// NewWithDocker membuka layar dengan klien Docker tertentu (dipakai test).
func NewWithDocker(env shared.Env, dc sysdocker.Client) *Model {
	return &Model{env: env, docker: dc, filter: ui.NewFilter("nama, user, folder, port, paket…"), table: ui.Table{Columns: []ui.Column{
		{Title: "Jenis", Width: 8},
		{Title: "Nama", Width: 18, Flex: 2},
		{Title: "User", Width: 10, Flex: 1},
		{Title: "Port", Width: 16, Flex: 2},
		{Title: "Asal", Width: 18, Flex: 2},
		{Title: "!", Width: 3, Right: true},
	}}}
}

func (m *Model) Title() string { return "Peta aplikasi" }

func (m *Model) Init() tea.Cmd {
	env := sysapps.Env{Runner: m.env.Runner, ProcRoot: m.env.ProcRoot, IsRoot: m.env.IsRoot, Docker: m.docker}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return loadedMsg{owner: m, rep: sysapps.Collect(ctx, env)}
	}
}

func (m *Model) Typing() bool      { return m.filter.Typing() }
func (m *Model) HandlesBack() bool { return m.filter.Active() }

func (m *Model) Keys() []key.Binding {
	b := func(k, d string) key.Binding { return key.NewBinding(key.WithKeys(k), key.WithHelp(k, d)) }
	return []key.Binding{b("↑↓", "pilih"), b("enter", "asal-usul lengkap"), b("/", "cari"), b("r", "muat ulang")}
}

func (m *Model) HelpText() string {
	return "Peta semua aplikasi yang sedang berjalan: container Docker, service systemd buatan admin atau yang membuka port, " +
		"dan proses yang dijalankan manual (tmux, screen, nohup, pm2). Untuk tiap aplikasi ditampilkan dari mana asalnya — " +
		"folder & file docker compose, folder build (Dockerfile), file unit systemd, paket apt — user yang menjalankannya, " +
		"port, folder kerja, dan tempat datanya. Kolom ! menghitung temuan yang sebaiknya dibereskan, mis. aplikasi yang tidak jalan lagi " +
		"setelah reboot, berjalan sebagai root, atau port Docker yang melewati ufw. " +
		"Tanpa root sebagian info (port & folder proses user lain) tidak terlihat; jalankan sudo ubt untuk gambaran lengkap. " +
		"Command setara: ubt apps (atau ubt apps --json)"
}

func (m *Model) apply() {
	m.shown = m.shown[:0]
	var rows [][]string
	for _, a := range m.rep.Apps {
		text := string(a.Kind) + " " + a.Name + " " + a.User + " " + a.Origin + " " + strings.Join(a.Ports, " ")
		for _, f := range a.Details {
			text += " " + f.Value
		}
		if !m.filter.Match(text) {
			continue
		}
		m.shown = append(m.shown, a)
		warn := ""
		if n := a.Warnings(); n > 0 {
			warn = fmt.Sprintf("%d", n)
		}
		rows = append(rows, []string{string(a.Kind), a.Name, a.User, strings.Join(a.Ports, ", "), a.Origin, warn})
	}
	m.table.SetRows(rows)
	m.table.CellStyle = func(row, col int) lipgloss.Style {
		if col == 5 && row < len(m.shown) && m.shown[row].Warnings() > 0 {
			return ui.Current.Warning
		}
		return lipgloss.NewStyle()
	}
}

func (m *Model) Update(msg tea.Msg) (nav.Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case loadedMsg:
		if msg.owner == m {
			m.loaded, m.rep = true, msg.rep
			m.apply()
		}
		return m, nil
	case nav.RefreshMsg:
		return m, m.Init()
	}
	if handled, changed, cmd := m.filter.Update(msg); handled {
		if changed {
			m.apply()
		}
		return m, cmd
	}
	if k, ok := msg.(tea.KeyPressMsg); ok {
		if m.table.HandleKey(k.String()) {
			return m, nil
		}
		switch k.String() {
		case "enter", "right", "l":
			if m.table.Cursor < len(m.shown) {
				return m, nav.Push(NewDetail(m.shown[m.table.Cursor]))
			}
		}
	}
	return m, nil
}

func (m *Model) View(width, height int) string {
	t := ui.Current
	if !m.loaded {
		return "\n " + t.Muted.Render("Memetakan aplikasi: port, container, service…")
	}
	warn := 0
	for _, a := range m.rep.Apps {
		warn += a.Warnings()
	}
	head := " " + t.Title.Render(fmt.Sprintf("Peta aplikasi (%d)", len(m.rep.Apps)))
	if warn > 0 {
		head += "   " + t.Warning.Render(fmt.Sprintf("⚠ %d temuan", warn))
	}
	lines := []string{"", head}
	for _, g := range m.rep.Gaps {
		lines = append(lines, ui.Wrap(t.Muted.Render("ℹ "+g), width, " "))
	}
	if m.filter.Active() {
		m.filter.SetWidth(width - 12)
		lines = append(lines, m.filter.View())
	}
	top := strings.Join(lines, "\n")
	if len(m.shown) == 0 {
		title := "Tidak ada aplikasi yang terdeteksi"
		if m.filter.Active() {
			title = "Tidak ada aplikasi yang cocok"
		}
		return top + "\n" + ui.EmptyState(title, "Yang dipetakan: container Docker yang berjalan, service systemd buatan admin atau yang membuka port, dan proses lain yang membuka port.",
			"tekan r untuk memuat ulang", width)
	}
	return ui.FitHeight(top+"\n"+m.table.View(width, height-lipgloss.Height(top)), width, height)
}

// detailModel menampilkan asal-usul lengkap satu aplikasi.
type detailModel struct {
	app    sysapps.App
	viewer ui.Viewer
	width  int
}

// NewDetail membuka detail satu aplikasi.
func NewDetail(a sysapps.App) *detailModel { return &detailModel{app: a} }

func (m *detailModel) Title() string { return m.app.Name }
func (m *detailModel) Init() tea.Cmd { return nil }

func (m *detailModel) Keys() []key.Binding {
	b := func(k, d string) key.Binding { return key.NewBinding(key.WithKeys(k), key.WithHelp(k, d)) }
	return []key.Binding{b("↑↓", "gulir"), b("esc", "kembali")}
}

func (m *detailModel) Update(msg tea.Msg) (nav.Screen, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		m.viewer.HandleKey(k.String())
	}
	return m, nil
}

// Lines merender isi detail untuk lebar tertentu.
func (m *detailModel) Lines(width int) []string {
	t := ui.Current
	a := m.app
	var out []string
	add := func(s string) { out = append(out, strings.Split(ui.Wrap(s, width-4, ""), "\n")...) }
	add(t.Title.Render(a.Name) + "  " + t.Muted.Render("["+string(a.Kind)+"] asal: "+a.Origin))
	add("")
	field := func(label, value string) {
		if value != "" {
			add(t.Subtle.Render(fmt.Sprintf("%-16s", label)) + value)
		}
	}
	// Versi lengkap user (mis. "root (bawaan image)") ada di Details; bila tidak ada, pakai ringkasnya.
	user := a.User
	for _, f := range a.Details {
		if f.Label == "User" {
			user = f.Value
		}
	}
	field("User", user)
	field("Port", strings.Join(a.Ports, ", "))
	for _, f := range a.Details {
		if f.Label != "User" {
			field(f.Label, f.Value)
		}
	}
	if len(a.Notes) > 0 {
		add("")
		add(t.Title.Render("Temuan"))
		for _, n := range a.Notes {
			if n.Warn {
				add(t.Warning.Render("⚠ ") + n.Text)
			} else {
				add(t.Muted.Render("ℹ ") + n.Text)
			}
		}
	}
	return out
}

func (m *detailModel) View(width, height int) string {
	if width != m.width || len(m.viewer.Lines) == 0 {
		m.width = width
		m.viewer.SetLines(m.Lines(width))
	}
	return "\n" + m.viewer.View(width, height-1, false)
}
