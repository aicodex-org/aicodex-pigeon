package appdir

// Moving magpie's folders to another disk (CHENGJIAHEGOXIS on X: from the
// Mac's own disk to an external SSD; buhaodeshiyehao on X: personal data
// kept on another disk). The folder magpie keeps its files in (Config) and
// the one for what it can fetch again (Cache) go under "pigeon" in the
// folder the user picks. The default cache moves as part of the profile.
// Original paths keep working through directory links. On Windows a
// junction can be used when a symlink needs privileges (#973). This also
// keeps paths in agent configs, skill links and MCP commands valid.
//
// A move is never made under a running magpie: the app asks for it
// (AskMove), quits, and the magpie it starts again makes it (MovePending,
// from the cli's startUp, once the one it replaces has exited and before
// anything is read or written). `magpie data move` makes it at once when no
// magpie answers at the gateway's address. Within one disk it is a rename;
// across disks a copy, and what was here is deleted only once the link is
// in place. A copy that fails (the disk full, a file unreadable) is deleted
// and everything stays where it was.
//
// Moving back (AskMove("")) copies the files home and takes the link away.
//
// The other disk unplugged is not a new magpie: a link that leads nowhere
// is Unreachable, and main stops with that error rather than start an
// empty setup in its place, which would read as everything lost and then
// be written over by whatever the user did next (#989). Connecting the
// disk again is the fix; the files never left it.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/product"
)

// MoveName is the folder made in the one the user picks: config and cache
// go into it.
const MoveName = product.ID

const (
	moveAsked  = "move-to.json"     // in Config: a move made at the next start
	moveResult = "move-result.json" // in Config: why the last one wasn't made
)

// Place is where magpie's folders are.
type Place struct {
	Config   string `json:"config"`             // where magpie reaches its files (~/.pigeon)
	Cache    string `json:"cache"`              // and its cache (~/.pigeon/cache)
	ConfigAt string `json:"configAt,omitempty"` // the folder Config links to, "" when it is no link
	CacheAt  string `json:"cacheAt,omitempty"`
	// Moved is the folder they were moved into (Dir(ConfigAt)), "" when
	// they are where magpie keeps them by default
	Moved string `json:"moved,omitempty"`
	// Pending is the folder a move asked for goes into at the next start,
	// "home" for back to the default; "" when none is asked for
	Pending string `json:"pending,omitempty"`
	Error   string `json:"error,omitempty"` // why the last move wasn't made
}

// Where says where magpie's folders are.
func Where() Place {
	p := Place{Config: Config(), Cache: Cache()}
	if t, ok := linkOf(p.Config); ok {
		p.ConfigAt = t
		p.Moved = filepath.Dir(t)
	}
	if t, ok := linkOf(p.Cache); ok {
		p.CacheAt = t
	} else if p.ConfigAt != "" && within(p.Cache, p.Config) {
		rel, _ := filepath.Rel(p.Config, p.Cache)
		p.CacheAt = filepath.Join(p.ConfigAt, rel)
	}
	if a, err := readAsked(); err == nil && a != nil {
		p.Pending = a.To
		if p.Pending == "" {
			p.Pending = "home"
		}
	}
	if b, err := os.ReadFile(filepath.Join(p.Config, moveResult)); err == nil {
		var r struct{ Error string }
		if json.Unmarshal(b, &r) == nil {
			p.Error = r.Error
		}
	}
	return p
}

type asked struct {
	To string    `json:"to"` // the folder config and cache go into; "" is home
	At time.Time `json:"at"`
}

func readAsked() (*asked, error) {
	b, err := os.ReadFile(filepath.Join(Config(), moveAsked))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var a asked
	if err := json.Unmarshal(b, &a); err != nil {
		return nil, fmt.Errorf("%s: %w", moveAsked, err)
	}
	return &a, nil
}

// Target is the folder magpie's folders go into when the user picks dir,
// checked: an absolute folder that is there and can be written in, whose
// "pigeon" folder is empty or not there yet (or is where they are now),
// and that is neither in magpie's folders nor holds them. "" is home.
func Target(dir string) (string, error) {
	cfg, cache := Config(), Cache()
	if _, err := profileIncludesCache(cfg, cache); err != nil {
		return "", err
	}
	if dir == "" {
		if _, ok := linkOf(cfg); !ok {
			if _, ok := linkOf(cache); !ok {
				return "", errors.New("magpie's files are in their default folder already")
			}
		}
		return "", nil
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("%s is not an absolute path", dir)
	}
	dir = filepath.Clean(dir)
	root := filepath.Join(dir, MoveName)
	if cur, ok := linkOf(cfg); ok && same(filepath.Dir(cur), root) {
		return "", fmt.Errorf("magpie's files are in %s already", root)
	}
	if err := checkMoveRoot(root, cfg, cache); err != nil {
		return "", err
	}
	if err := canWrite(dir); err != nil {
		return "", err
	}
	return root, nil
}

// checkMoveRoot rules out a destination that would copy part of a folder
// into itself, including through a directory link.
func checkMoveRoot(root, cfg, cache string) error {
	if !filepath.IsAbs(root) {
		return fmt.Errorf("%s is not an absolute path", root)
	}
	dir := filepath.Dir(root)
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a folder", dir)
	}
	parent, err := movePath(dir)
	if err != nil {
		return err
	}
	dest, err := movePath(root)
	if err != nil {
		return err
	}
	for _, at := range []string{cfg, cache} {
		source, err := movePath(at)
		if err != nil {
			return err
		}
		// The selected folder must still be reachable after moving the
		// source. Its pigeon subfolder could be a link out of the source.
		if moveUsesPath(root, at, source) || within(parent, source) ||
			same(source, dest) || within(dest, source) || within(source, dest) {
			return fmt.Errorf("destination %s overlaps Pigeon's folder %s", root, at)
		}
	}
	return emptyOrNone(root)
}

// movePath resolves links in a path even when the final directories are
// missing. An existing link to a missing target is an error.
func movePath(path string) (string, error) {
	resolved, err := resolveMovePath(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return resolved, err
	}
	if _, lerr := os.Lstat(path); !errors.Is(lerr, fs.ErrNotExist) {
		return "", err
	}
	parent := filepath.Dir(path)
	if parent == path {
		return "", err
	}
	resolved, err = movePath(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, filepath.Base(path)), nil
}

// profileIncludesCache checks whether the cache travels with the profile.
// A separately configured cache that reaches into the profile's current
// physical target must go through the original profile path to stay usable.
func profileIncludesCache(cfg, cache string) (bool, error) {
	if within(cache, cfg) {
		return true, nil
	}
	realConfig, configErr := movePath(cfg)
	realCache, cacheErr := movePath(cache)
	if configErr != nil || cacheErr != nil || !within(realCache, realConfig) {
		return false, nil
	}
	configEntry, err := moveEntry(cfg)
	if err != nil {
		return false, err
	}
	if same(configEntry, realConfig) || moveUsesPath(cache, cfg, configEntry) {
		return true, nil
	}
	return false, fmt.Errorf("cache path %s points inside the current profile target %s; point it through %s before moving Pigeon's files", cache, realConfig, cfg)
}

// moveUsesPath checks which directories a path crosses, including the
// intermediate directories hidden behind a chain of directory links.
func moveUsesPath(path string, dirs ...string) bool {
	followed := map[string]bool{}
	var visit func(string) bool
	visit = func(path string) bool {
		for p := path; ; p = filepath.Dir(p) {
			for _, dir := range dirs {
				if same(p, dir) {
					return true
				}
			}
			if !followed[p] {
				followed[p] = true
				if target, ok := linkOf(p); ok {
					if rest, err := filepath.Rel(p, path); err == nil && visit(filepath.Join(target, rest)) {
						return true
					}
				}
			}
			if filepath.Dir(p) == p {
				return false
			}
		}
	}
	return visit(path)
}

// moveEntry resolves the parent but leaves a link at the last component intact.
func moveEntry(path string) (string, error) {
	dir, err := movePath(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, filepath.Base(path)), nil
}

// canWrite says whether a file can be made in dir.
func canWrite(dir string) error {
	f, err := os.CreateTemp(dir, ".magpie-write-*")
	if err != nil {
		return fmt.Errorf("can't write in %s: %w", dir, err)
	}
	name := f.Name()
	f.Close()
	return os.Remove(name)
}

// emptyOrNone is nil when dir isn't there or is an empty folder.
func emptyOrNone(dir string) error {
	es, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(es) > 0 {
		return fmt.Errorf("%s has files in it already: pick another folder, or empty it", dir)
	}
	return nil
}

// AskMove has magpie's folders moved into the folder named "pigeon" in
// dir, or home for "", when magpie next starts. It checks the folder now,
// so the user hears what is wrong with it before magpie quits.
func AskMove(dir string) (string, error) {
	root, err := Target(dir)
	if err != nil {
		return "", err
	}
	// what this magpie didn't start, and that won't end when it quits,
	// would hold the folder at the next start too (#7812)
	if hs, ok := holders(); ok {
		if o := notOurs(hs); len(o) > 0 {
			return "", &HeldError{Dir: Config(), Holders: o}
		}
	}
	b, _ := json.Marshal(asked{To: root, At: time.Now()})
	if err := os.WriteFile(filepath.Join(Config(), moveAsked), b, 0o600); err != nil {
		return "", err
	}
	os.Remove(filepath.Join(Config(), moveResult))
	return root, nil
}

// MoveAsked says whether a move is asked for, to be made at the next start.
func MoveAsked() bool {
	_, err := os.Stat(filepath.Join(Config(), moveAsked))
	return err == nil
}

// CancelMove forgets a move asked for.
func CancelMove() error {
	err := os.Remove(filepath.Join(Config(), moveAsked))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// MovePending makes the move AskMove asked for, if one was. It is made
// once: the request is taken away first, so a move that fails, or a magpie
// that dies in it, isn't tried at every start. Why it failed is kept for
// Settings to say. The caller makes sure no other magpie is running.
func MovePending() (bool, error) {
	a, err := readAsked()
	if a == nil && err == nil {
		return false, nil
	}
	os.Remove(filepath.Join(Config(), moveAsked))
	if err == nil {
		err = Move(a.To)
	}
	if err != nil {
		b, _ := json.Marshal(map[string]string{"error": err.Error()})
		os.WriteFile(filepath.Join(Config(), moveResult), b, 0o600)
		log.Printf("appdir: magpie's folders weren't moved: %v", err)
		return false, err
	}
	os.Remove(filepath.Join(Config(), moveResult))
	log.Printf("appdir: magpie's folders are in %s now", Where().Moved)
	return true, nil
}

// Move moves the profile and any separate cache under root, or brings
// them home when root is empty. Pigeon must be stopped.
func Move(root string) error {
	waitFree() // what ran under the magpie that just quit may still be ending
	cfg, cache := Config(), Cache()
	cacheMovesWithProfile, err := profileIncludesCache(cfg, cache)
	if err != nil {
		return err
	}
	prev, _ := linkOf(cfg) // the folder on the other disk, for a move home
	cfgTo, cacheTo := cfg, cache
	if root != "" {
		if err := checkMoveRoot(root, cfg, cache); err != nil {
			return err
		}
		// Create only Pigeon's directory. An unplugged mount point or a
		// removed destination above it must stay missing.
		if err := os.Mkdir(root, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		cfgTo, cacheTo = filepath.Join(root, "config"), filepath.Join(root, "cache")
	}
	if err := moveOne(cfg, cfgTo); err != nil {
		return err
	}
	if !cacheMovesWithProfile {
		if err := moveOne(cache, cacheTo); err != nil {
			return fmt.Errorf("magpie's files moved, but its cache didn't: %w", err)
		}
	}
	if root == "" && prev != "" {
		// the folder they were in on the other disk, if nothing else is in it
		os.Remove(filepath.Dir(prev))
	}
	return nil
}

// moveOne moves the folder magpie reaches at at so that it is at to: to
// another disk with a link left at at, or home (to == at), the link
// replaced by the folder.
func moveOne(at, to string) error {
	cur, linked := linkOf(at)
	if !linked {
		cur = at
	}
	if same(cur, to) {
		return nil
	}
	fi, err := os.Stat(cur)
	there := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if there && !fi.IsDir() {
		return fmt.Errorf("%s is not a folder", cur)
	}
	if linked && !there {
		return &UnreachableError{Link: at, Target: cur}
	}
	if there {
		// before anything is copied: on Windows a folder something has a
		// file in open can't be renamed, which the move does at its end
		if err := movable(cur); err != nil {
			return err
		}
	}
	if to == at { // home: the link replaced by its folder, renamed or copied here
		if err := os.Remove(at); err != nil { // the link only
			return err
		}
		if rename(cur, at) == nil {
			return nil
		}
		if err := dirLink(cur, at); err != nil {
			return fmt.Errorf("can't link %s to %s again: %w", at, cur, err)
		}
		tmp := at + ".moving"
		os.RemoveAll(tmp) // a copy a magpie that died in this left; the folder itself is still there
		if err := copyTree(cur, tmp); err != nil {
			os.RemoveAll(tmp)
			return err
		}
		if err := os.Remove(at); err != nil { // the link only
			os.RemoveAll(tmp)
			return err
		}
		if err := os.Rename(tmp, at); err != nil {
			dirLink(cur, at)
			os.RemoveAll(tmp)
			return err
		}
		return os.RemoveAll(cur)
	}
	if _, err := os.Lstat(to); !errors.Is(err, fs.ErrNotExist) {
		if err == nil {
			return fmt.Errorf("%s already exists: pick another folder", to)
		}
		return err
	}
	if !there { // nothing yet (no cache made): an empty folder there
		if err := os.Mkdir(to, 0o700); err != nil {
			return err
		}
		if linked {
			os.Remove(at)
		} else {
			os.MkdirAll(filepath.Dir(at), 0o755)
		}
		return dirLink(to, at)
	}
	renamed := rename(cur, to) == nil
	if !renamed {
		// Stage the copy beside the destination. A folder that appears
		// after validation may hold data owned by somebody else.
		tmp, err := os.MkdirTemp(filepath.Dir(to), ".pigeon-moving-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		if err := copyTree(cur, tmp); err != nil {
			return err
		}
		if err := os.Rename(tmp, to); err != nil {
			return err
		}
	}
	// what is at at now: a link to cur, or (not linked, copied) the folder
	// itself, put aside until the link is made
	aside := ""
	switch {
	case linked:
		if err := os.Remove(at); err != nil {
			undoMove(renamed, cur, to)
			return err
		}
	case !renamed:
		aside = at + ".moved"
		os.RemoveAll(aside)
		if err := os.Rename(at, aside); err != nil {
			os.RemoveAll(to)
			return err
		}
	}
	if err := dirLink(to, at); err != nil {
		switch {
		case linked:
			undoMove(renamed, cur, to)
			dirLink(cur, at)
		case renamed:
			os.Rename(to, at)
		default:
			os.Rename(aside, at)
			os.RemoveAll(to)
		}
		return fmt.Errorf("can't link %s to %s: %w", at, to, err)
	}
	switch {
	case aside != "":
		os.RemoveAll(aside)
	case linked && !renamed:
		os.RemoveAll(cur)
	}
	return nil
}

// rename moves a folder within one disk; across disks it fails and the
// folder is copied (a test has it fail to copy on one disk).
var rename = os.Rename

// undoMove puts a folder renamed from cur to to back, or deletes the copy.
func undoMove(renamed bool, cur, to string) {
	if renamed {
		os.Rename(to, cur)
	} else {
		os.RemoveAll(to)
	}
}

// copyTree copies from into a new or empty folder, preserving file modes,
// times and links. It skips sockets and other special files.
func copyTree(from, to string) error {
	return filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
		dst := filepath.Join(to, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(dst, info.Mode().Perm()|0o700)
		case info.Mode()&fs.ModeSymlink != 0 || runtime.GOOS == "windows" && info.Mode()&fs.ModeIrregular != 0:
			return copyLink(p, dst, info)
		case !d.Type().IsRegular():
			return nil
		}
		if err := copyFile(p, dst, info.Mode().Perm()); err != nil {
			return err
		}
		return os.Chtimes(dst, info.ModTime(), info.ModTime())
	})
}

func copyFile(from, to string, mode fs.FileMode) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// UnreachableError is one of magpie's folders moved to a folder that isn't
// there now: the disk it is on isn't connected.
type UnreachableError struct {
	Link, Target string
}

func (e *UnreachableError) Error() string {
	return fmt.Sprintf("magpie's files were moved to %s, which isn't there now: connect the disk it is on, then open magpie again (%s links to it)", e.Target, e.Link)
}

// Unreachable is an UnreachableError when magpie's folder, or its cache,
// is a link to a folder that isn't there; nil otherwise. main stops on it
// before anything is read or written: magpie started on an empty folder in
// its place would look like a setup lost.
func Unreachable() error {
	for _, at := range []string{Config(), Cache()} {
		// a magpie that died between movable's two renames
		if _, err := os.Lstat(at); errors.Is(err, fs.ErrNotExist) {
			os.Rename(at+checkSuffix, at)
		}
		t, ok := linkOf(at)
		if !ok {
			continue
		}
		if _, err := os.Stat(t); errors.Is(err, fs.ErrNotExist) {
			return &UnreachableError{Link: at, Target: t}
		}
	}
	return nil
}

// linkOf is the folder p links to, absolute, when p is a link (a symlink,
// or a junction on Windows, which Go reports as irregular).
func linkOf(p string) (string, bool) {
	fi, err := os.Lstat(p)
	if err != nil {
		return "", false
	}
	if fi.Mode()&fs.ModeSymlink == 0 && !(runtime.GOOS == "windows" && fi.Mode()&fs.ModeIrregular != 0) {
		return "", false
	}
	t, err := os.Readlink(p)
	if err != nil {
		return "", false
	}
	if runtime.GOOS == "windows" {
		t = strings.TrimPrefix(t, `\??\`)
	}
	if !filepath.IsAbs(t) {
		t = filepath.Join(filepath.Dir(p), t)
	}
	return filepath.Clean(t), true
}

// same says whether a and b name one folder.
func same(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}
