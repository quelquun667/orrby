package setup

import (
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/quelquun667/orrby/internal/space"
)

// Offer lists the folders under mountsDir (ListMounts) with what the wizard
// and Administration > Storage show about each: the reason it cannot be
// mounted (space.ResolveRoot: the data folder, by path or by file identity),
// and whether its file system is mounted read-only (it can then only be a
// read-only space in practice: every write would fail).
func Offer(mountsDir, dataDir string) ([]Mount, error) {
	mounts, err := ListMounts(mountsDir)
	if err != nil {
		return nil, err
	}
	for i := range mounts {
		_, mounts[i].Problem = ResolveMount(mounts[i].Path, mountsDir, dataDir)
		mounts[i].ReadOnlyFS = readOnlyFS(mounts[i].Path)
	}
	return mounts, nil
}

// RootProblem is why root cannot be a mount root, "" if it can.
func RootProblem(root, mountsDir, dataDir string) space.RootReason {
	_, reason := ResolveMount(root, mountsDir, dataDir)
	return reason
}

// ProblemDenied: the folder cannot be read by the server (permissions).
const ProblemDenied space.RootReason = "denied"

// ResolveMount checks a mount root with space.ResolveRoot and returns it
// resolved, or why it is refused. The resolved folder must sit directly in
// the mounts folder (resolved too): a folder deeper down, reached through a
// link or named by hand, could be a folder of another mounted space, and two
// spaces would then index, trash and delete the same files. It must also be
// readable (ProblemDenied). A server without a data folder (dataDir "":
// only servers built by tests) has nothing of its own to keep apart, so
// only the rules of the mounts folder apply; Orrby itself always has one.
func ResolveMount(root, mountsDir, dataDir string) (string, space.RootReason) {
	var resolved string
	if dataDir == "" {
		r, reason := resolveUnderMounts(root, mountsDir)
		if reason != "" {
			return "", reason
		}
		resolved = r
	} else {
		r, err := space.ResolveRoot(root, mountsDir, dataDir)
		var re *space.RootError
		switch {
		case errors.As(err, &re):
			return "", re.Reason
		case err != nil:
			return "", space.RootMissing
		}
		resolved = r
	}
	md, err := filepath.EvalSymlinks(mountsDir)
	if err != nil || filepath.Dir(resolved) != md {
		return "", space.RootNotUnderMounts
	}
	if !readable(resolved) {
		return "", ProblemDenied
	}
	return resolved, ""
}

// readable reports whether the server can list the folder dir.
func readable(dir string) bool {
	f, err := os.Open(dir) //nolint:gosec // a mount root, already resolved and checked
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	_, err = f.Readdirnames(1)
	return err == nil || errors.Is(err, io.EOF)
}

func resolveUnderMounts(root, mountsDir string) (string, space.RootReason) {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return "", space.RootBadPath
	}
	rr, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", space.RootMissing
	}
	md, err := filepath.EvalSymlinks(mountsDir)
	if err != nil || rr == md || !space.Contains(md, rr) {
		return "", space.RootNotUnderMounts
	}
	if fi, err := os.Stat(rr); err != nil || !fi.IsDir() {
		return "", space.RootNotDir
	}
	return rr, ""
}
