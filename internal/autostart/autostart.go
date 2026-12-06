// Package autostart starts CouchMote when the user logs in, with each
// system's own per-user mechanism: the HKCU Run registry key on Windows (the
// list Task Manager shows under Startup apps), an XDG autostart desktop
// entry on Linux. Nothing needs administrator rights.
package autostart

import (
	"fmt"
	"strings"
)

// Plan describes what Install writes, so it can be shown before it acts.
type Plan struct {
	Mechanism string // what kind of entry
	Location  string // where it is written
	Command   string // what runs at login
}

func (p Plan) String() string {
	return fmt.Sprintf("%s\n  where: %s\n  runs:  %s", p.Mechanism, p.Location, p.Command)
}

// WindowsCommand is the Run value for exe.
func WindowsCommand(exe string) (string, error) {
	if strings.ContainsAny(exe, "\"\r\n") {
		return "", fmt.Errorf("unsupported characters in %q", exe)
	}
	return `"` + exe + `" serve --background`, nil
}

// DesktopEntry is the XDG autostart file for exe.
func DesktopEntry(exe string) (string, error) {
	if strings.ContainsAny(exe, "\r\n") {
		return "", fmt.Errorf("unsupported characters in %q", exe)
	}
	quoted := `"` + strings.NewReplacer(`\`, `\\\\`, `"`, `\\"`, "`", "\\\\`", "$", `\\$`).Replace(exe) + `"`
	return "[Desktop Entry]\n" +
		"Type=Application\n" +
		"Name=CouchMote\n" +
		"Comment=Start the CouchMote TV remote\n" +
		"Exec=" + quoted + " serve --background\n" +
		"Terminal=false\n" +
		"X-GNOME-Autostart-enabled=true\n", nil
}
