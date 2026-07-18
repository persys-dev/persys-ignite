// Package gitctl implements Ignite's "Git Controller": cloning/pulling the
// GitOps source-of-truth repository and tracking revisions. It shells out to
// the system `git` binary rather than embedding a Go git library, which
// keeps Ignite a small, dependency-light static binary and lets operators
// rely on their existing git configuration (SSH keys, credential helpers,
// commit signature verification via `git verify-commit`/gpg) unmodified.
package gitctl

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type Controller struct {
	RepoURL string
	Branch  string
	Dir     string // local clone path
}

func New(repoURL, branch, dir string) *Controller {
	if branch == "" {
		branch = "main"
	}
	return &Controller{RepoURL: repoURL, Branch: branch, Dir: dir}
}

func (c *Controller) run(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = c.Dir
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, stderr.String())
	}
	return strings.TrimSpace(out.String()), nil
}

// EnsureCloned clones the repo if Dir doesn't yet contain a checkout.
func (c *Controller) EnsureCloned(ctx context.Context) error {
	if _, err := os.Stat(filepath.Join(c.Dir, ".git")); err == nil {
		return nil // already cloned
	}
	if err := os.MkdirAll(filepath.Dir(c.Dir), 0o750); err != nil {
		return fmt.Errorf("creating parent dir: %w", err)
	}
	cmd := exec.CommandContext(ctx, "git", "clone","--depth=1", "--branch", c.Branch, "--single-branch", c.RepoURL, c.Dir)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git clone %s: %w: %s", c.RepoURL, err, stderr.String())
	}
	return nil
}

// Pull fetches and, if it's safe to do so, fast-forwards the local
// checkout to match origin/<branch>. It returns whether HEAD moved, the
// resulting commit SHA, and whether local state was preserved instead of
// being overwritten.
//
// "Safe" specifically excludes two cases where a naive `reset --hard`
// would destroy work that only exists locally:
//   - the working tree has uncommitted changes (including a brand new,
//     never-committed file -- e.g. a cluster.yaml `ignite init` just wrote
//     that hasn't been committed yet);
//   - the local branch has commits origin/<branch> doesn't have yet (e.g.
//     cluster.yaml was committed locally but never pushed, or origin has
//     no commits on this branch at all yet because nothing's been pushed).
//
// In either case, Pull leaves the checkout exactly as it is and reports
// usedLocal=true, so callers can prefer what's on disk over what's (or
// isn't) upstream, and tell the operator why.
func (c *Controller) Pull(ctx context.Context) (changed bool, commit string, usedLocal bool, err error) {
	before, err := c.CurrentCommit(ctx)
	if err != nil {
		return false, "", false, err
	}
	if _, err := c.run(ctx, "fetch", "--prune", "origin", c.Branch); err != nil {
		return false, "", false, err
	}

	dirty, err := c.isDirty(ctx)
	if err != nil {
		return false, "", false, err
	}
	ahead := dirty || c.localAheadOfOrRemoteMissing(ctx)
	if ahead {
		return false, before, true, nil
	}

	if _, err := c.run(ctx, "checkout", c.Branch); err != nil {
		return false, "", false, err
	}
	if _, err := c.run(ctx, "reset", "--hard", "origin/"+c.Branch); err != nil {
		return false, "", false, err
	}
	after, err := c.CurrentCommit(ctx)
	if err != nil {
		return false, "", false, err
	}
	return after != before, after, false, nil
}

// isDirty reports whether the working tree has any uncommitted changes,
// including untracked files (so a just-created-but-not-yet-committed
// cluster.yaml counts as dirty).
func (c *Controller) isDirty(ctx context.Context) (bool, error) {
	out, err := c.run(ctx, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	return out != "", nil
}

// localAheadOfOrRemoteMissing reports whether HEAD has commits that
// origin/<branch> doesn't have -- meaning a hard reset to origin would
// drop them. Also true (conservatively) if origin/<branch> doesn't exist
// at all yet, e.g. a brand new repo nothing has been pushed to: in that
// case there's nothing safe to reset to, so local state wins by default.
func (c *Controller) localAheadOfOrRemoteMissing(ctx context.Context) bool {
	out, err := c.run(ctx, "rev-list", "--count", "origin/"+c.Branch+"..HEAD")
	if err != nil {
		return true // origin/<branch> likely doesn't exist yet -- treat as "can't safely reset"
	}
	return out != "0"
}

// CurrentCommit returns the SHA of HEAD in the local checkout, or "" if
// there's no checkout yet, or the checkout exists but has no commits yet
// (an "unborn" branch -- e.g. right after cloning a brand new, empty
// upstream repo, before anything's been committed).
func (c *Controller) CurrentCommit(ctx context.Context) (string, error) {
	if _, err := os.Stat(filepath.Join(c.Dir, ".git")); err != nil {
		return "", nil
	}
	out, err := c.run(ctx, "rev-parse", "HEAD")
	if err != nil {
		return "", nil
	}
	return out, nil
}

// VerifySignature checks the GPG signature of a commit using `git
// verify-commit`. Callers should treat a non-nil error as "unsigned or
// unverifiable" and decide (via GitOps policy) whether to proceed; Ignite
// itself does not hardcode a fail-closed policy so this can be adopted
// incrementally.
func (c *Controller) VerifySignature(ctx context.Context, commit string) error {
	_, err := c.run(ctx, "verify-commit", commit)
	return err
}

// FilePath resolves a path relative to the repo checkout, e.g. the cluster
// manifest file.
func (c *Controller) FilePath(rel string) string {
	return filepath.Join(c.Dir, rel)
}
