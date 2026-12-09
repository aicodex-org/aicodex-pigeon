package cli

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/yetone/magpie/internal/daemon"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/product"
	"github.com/yetone/magpie/internal/uninstall"
	"github.com/yetone/magpie/internal/update"
)

const uninstallUsage = "usage: pigeon uninstall [--yes] [--keep-data]"

// what uninstallCmd asks of the system; the tests put fakes in
var (
	servedBy      = gateway.ServedBy
	serviceStatus = daemon.Get
	runUninstall  = uninstall.Run
	runKeepData   = uninstall.KeepData
	runDataAfter  = uninstall.AfterExit
)

// magpie uninstall [--yes]: every agent disconnected and put back as it
// was, Pigeon's service, login item and shortcuts removed, then its own
// files (uninstall.Run). Deleting Pigeon's folders by hand left Codex
// pointed at a gateway that was gone (Jevik_AI on X). It asks first on a
// terminal; with no terminal to ask on, only --yes does it. --keep-data
// does all but deleting its files, for install.sh --uninstall, which keeps
// them for Pigeon installed again.
func uninstallCmd(args []string) error {
	yes, keepData := false, false
	for _, a := range args {
		switch a {
		case "--yes", "-y":
			yes = true
		case "--keep-data":
			keepData = true
		default:
			return fmt.Errorf("unknown %q: nothing was changed\n%s", a, uninstallUsage)
		}
	}
	// a magpie still running would serve, and keep writing its files,
	// after its folders are gone: the service is stopped here, anything
	// else is quit first
	if s := servedBy(); s.Running && s.Pid != os.Getpid() {
		if st, err := serviceStatus(); err != nil || !st.Installed || st.PID != 0 && st.PID != s.Pid {
			how := "Pigeon"
			switch s.Serves {
			case "app", "tray":
				how = "Pigeon's app"
			case "serve", "tui", "web":
				how = "pigeon " + s.Serves
			}
			pid := ""
			if s.Pid != 0 {
				pid = " (pid " + strconv.Itoa(s.Pid) + ")"
			}
			return fmt.Errorf("%s is running%s: quit it first, or uninstall from the app's Settings › Uninstall Pigeon. Nothing was changed", how, pid)
		}
	}
	connected := uninstall.Connected()
	remove, keep := uninstall.Folders()
	if keepData {
		remove, keep = nil, ""
	}
	if !yes {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			if keepData {
				return fmt.Errorf("this disconnects every agent and removes Pigeon's service and shortcuts; run it with --yes to do so without being asked")
			}
			return fmt.Errorf("this disconnects every agent and deletes Pigeon's settings, providers and usage; run it with --yes to do so without being asked")
		}
		fmt.Println("This takes Pigeon off this computer:")
		if len(connected) > 0 {
			var names []string
			for _, a := range connected {
				names = append(names, a.Name)
			}
			fmt.Println("  · disconnects", strings.Join(names, ", "), "and puts back what each had (what you changed by hand since stays)")
		}
		fmt.Println("  · removes Pigeon's background service, opening at login and shortcuts")
		for _, p := range remove {
			fmt.Println("  · deletes", p)
		}
		if keep != "" {
			fmt.Println("  · keeps", keep, "(skills and servers your agents use)")
		}
		if keepData {
			fmt.Println("  · keeps Pigeon's settings, providers and usage, for Pigeon installed again")
			fmt.Print("Uninstall Pigeon? [y/N] ")
		} else {
			fmt.Print("Uninstall Pigeon? Your providers, keys and usage in Pigeon can't be brought back. [y/N] ")
		}
		line, _ := stdin().ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			return fmt.Errorf("nothing was changed")
		}
	}
	run := runUninstall
	if keepData {
		run = runKeepData
	}
	r := run(context.Background())
	for _, l := range r.Says() {
		switch {
		case strings.HasPrefix(l, "✓"):
			fmt.Println(green.Render("✓") + l[len("✓"):])
		case strings.HasPrefix(l, "!"):
			fmt.Println(amber.Render("!") + l[1:])
		default:
			fmt.Println(muted.Render(l))
		}
	}
	if r.CodexApp {
		fmt.Println(amber.Render("!"), "the Codex app is still on what it read before: quit it and open it again")
	}
	// install.sh --uninstall deletes magpie itself after this (a
	// downloaded copy too) and says so, so the lines about it are its own.
	script := os.Getenv("PIGEON_UNINSTALL_SCRIPT") == "1"
	if r.Exe != "" && !script {
		if p := update.PackagedBy(r.Exe); p != nil && p.Manager == "dpkg" && p.Package == product.PackageName {
			fmt.Println(muted.Render("  Remove the package with sudo apt remove " + p.Package))
		} else if runtime.GOOS == "windows" {
			fmt.Println(muted.Render("  If Pigeon was installed with Setup, remove it through Windows Installed apps. Otherwise remove " + r.Exe))
		} else {
			fmt.Println(muted.Render("  Pigeon itself is left at " + r.Exe + ": delete it to finish"))
		}
	}
	if r.Failed() {
		return fmt.Errorf("some of Pigeon couldn't be taken off; what is marked ! above is left")
	}
	if !script {
		fmt.Println(green.Render("✓"), "Pigeon is uninstalled")
	}
	return nil
}

// uninstallData is `magpie uninstall --data-after <pid>`, which the app
// starts as it quits from Settings › Uninstall Pigeon: once the app has
// ended, its files are deleted (WebView2 holds its folder open while the
// app runs).
func uninstallData(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: pigeon uninstall --data-after <pid>")
	}
	// 0 or less is no process: kill(0) asks this process group, which
	// is alive as long as this runs, and the files went only at the wait's end
	pid, err := strconv.Atoi(args[0])
	if err != nil || pid <= 0 || pid == os.Getpid() {
		return fmt.Errorf("--data-after takes the app's process id, not %q: nothing was changed", args[0])
	}
	r := runDataAfter(pid, 2*time.Minute)
	for _, l := range r.Says() {
		fmt.Println(l)
	}
	if r.Failed() {
		return fmt.Errorf("Pigeon's data could not be fully removed")
	}
	return nil
}
