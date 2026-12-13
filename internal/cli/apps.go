package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/arif-rachim/ubuntu-tool/internal/run"
	"github.com/arif-rachim/ubuntu-tool/internal/sys/apps"
	"github.com/arif-rachim/ubuntu-tool/internal/sys/docker"
)

// Apps menjalankan `ubt apps [--json]`: peta semua aplikasi yang berjalan beserta asal-usulnya.
func Apps(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("apps", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "keluaran JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	r := run.NewReal()
	rep := apps.Collect(ctx, apps.Env{Runner: r, ProcRoot: ProcRoot, IsRoot: r.IsRoot, Docker: docker.NewClient()})
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			return 1
		}
		return 0
	}
	fmt.Fprint(stdout, FormatApps(rep))
	return 0
}

// FormatApps menampilkan peta aplikasi sebagai teks biasa.
func FormatApps(rep apps.Report) string {
	var b strings.Builder
	if len(rep.Apps) == 0 {
		b.WriteString("Tidak ada aplikasi yang terdeteksi (container, service buatan admin, atau proses yang membuka port).\n")
	}
	for i, a := range rep.Apps {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "■ %s  [%s]  user: %s  ·  asal: %s\n", a.Name, a.Kind, a.User, a.Origin)
		if len(a.Ports) > 0 {
			fmt.Fprintf(&b, "  %-16s%s\n", "Port", strings.Join(a.Ports, ", "))
		}
		for _, f := range a.Details {
			fmt.Fprintf(&b, "  %-16s%s\n", f.Label, f.Value)
		}
		for _, n := range a.Notes {
			mark := "ℹ"
			if n.Warn {
				mark = "⚠"
			}
			fmt.Fprintf(&b, "  %s %s\n", mark, n.Text)
		}
	}
	for _, g := range rep.Gaps {
		fmt.Fprintf(&b, "\nCatatan: %s\n", g)
	}
	return b.String()
}
