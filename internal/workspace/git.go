package workspace

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const gitTimeout = 60 * time.Second

// StateDirName is the only directory Ringmaster adds to a project (besides
// ringmaster.toml). The project directory itself is the git repository.
const StateDirName = ".ringmaster"

// WorktreesDir is where per-task git worktrees live.
func WorktreesDir(projectRoot string) string {
	return filepath.Join(projectRoot, StateDirName, "worktrees")
}

// Ringmaster's own identity. It signs a commit only when the user has no git
// identity (see CommitAuthor); otherwise commits are the user's alone, and
// Ringmaster's part is recorded in the commit message and its trailers.
const (
	committerName  = "Ringmaster"
	committerEmail = "ringmaster@local"
)

// Git subcommands that write a commit or an annotated tag, and so carry the
// user's name.
var commitCommands = map[string]bool{
	"commit": true, "commit-tree": true, "merge": true,
	"cherry-pick": true, "revert": true, "rebase": true, "am": true,
	// An annotated tag names its tagger, who should be the user as well
	"tag": true,
}

// RunGit runs a git command with -C <repoPath> explicitly.
func RunGit(ctx context.Context, repoPath string, args ...string) (string, error) {
	cmdArgs := append([]string{"-C", repoPath}, args...)
	tCtx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()

	cmd := exec.CommandContext(tCtx, "git", cmdArgs...)
	// Git wants a committer for reflog entries too; a commit gets the real one below
	cmd.Env = append(os.Environ(),
		"GIT_COMMITTER_NAME="+committerName,
		"GIT_COMMITTER_EMAIL="+committerEmail,
	)
	if len(args) > 0 && commitCommands[args[0]] {
		// Author and committer are the same person, so a git host shows the
		// commit under one name: the project owner's
		author := CommitAuthor(ctx, repoPath)
		cmd.Env = append(cmd.Env,
			"GIT_AUTHOR_NAME="+author.Name, "GIT_AUTHOR_EMAIL="+author.Email,
			"GIT_COMMITTER_NAME="+author.Name, "GIT_COMMITTER_EMAIL="+author.Email,
		)
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	outStr := stdout.String()
	errStr := stderr.String()

	if err != nil {
		combined := strings.TrimSpace(outStr + "\n" + errStr)
		return outStr, fmt.Errorf("git %s failed: %w (output: %s)", strings.Join(args, " "), err, combined)
	}

	return outStr, nil
}

// Author is who Ringmaster's commits in a repository are attributed to.
type Author struct {
	Name  string `json:"name"`
	Email string `json:"email"`
	// IsUser is false when the user has no git identity and Ringmaster's own
	// is used instead; such commits will not link to anyone's account.
	IsUser bool `json:"is_user"`
}

// CommitAuthor returns who Ringmaster's commits in repoPath are made as,
// both author and committer: the identity the user has set up for git, so
// the work shows up as theirs. In
// order: GIT_AUTHOR_NAME/EMAIL from the environment, then
// user.name/user.email from git config (the repository's, else the global
// one). Ringmaster's own identity is the fallback when the user has none,
// so a commit never fails for want of an author.
func CommitAuthor(ctx context.Context, repoPath string) Author {
	if n, e := os.Getenv("GIT_AUTHOR_NAME"), os.Getenv("GIT_AUTHOR_EMAIL"); n != "" && e != "" {
		return Author{Name: n, Email: e, IsUser: true}
	}

	name := gitConfig(ctx, repoPath, "user.name")
	email := gitConfig(ctx, repoPath, "user.email")

	// Earlier versions wrote Ringmaster's identity into the repository's own
	// config when the user had none. If that placeholder is still there, the
	// user's global identity is theirs, and without one they have none.
	if email == committerEmail {
		name = gitConfig(ctx, repoPath, "--global", "user.name")
		email = gitConfig(ctx, repoPath, "--global", "user.email")
	}

	if name == "" || email == "" || email == committerEmail {
		return Author{Name: committerName, Email: committerEmail}
	}
	return Author{Name: name, Email: email, IsUser: true}
}

// gitConfig reads one git config value, "" when it is unset.
func gitConfig(ctx context.Context, repoPath string, args ...string) string {
	tCtx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmdArgs := append([]string{"-C", repoPath, "config", "--get"}, args...)
	out, err := exec.CommandContext(tCtx, "git", cmdArgs...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// ManifestName is the project manifest Ringmaster writes next to the code.
const ManifestName = "ringmaster.toml"

// EnsureStateExcluded lists .ringmaster/ and the project's ringmaster.toml in
// the repo's info/exclude, so that neither shows up in git status or gets
// committed, without touching the project's own .gitignore. info/exclude
// lives in the common git dir, so it also covers every task worktree. It is
// local to this clone: nothing about it is pushed.
//
// A manifest the user has chosen to commit (git add -f) stays tracked; an
// exclude entry does not affect tracked files.
func EnsureStateExcluded(ctx context.Context, repoPath string) error {
	out, err := RunGit(ctx, repoPath, "rev-parse", "--git-common-dir")
	if err != nil {
		return err
	}
	commonDir := strings.TrimSpace(out)
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(repoPath, commonDir)
	}
	excludePath := filepath.Join(commonDir, "info", "exclude")

	// The leading slash anchors the manifest to the repository root, so a file
	// of the same name deeper in the project is not hidden
	wanted := []string{StateDirName + "/", "/" + ManifestName}

	existing, _ := os.ReadFile(excludePath)
	present := map[string]bool{}
	for _, line := range strings.Split(string(existing), "\n") {
		present[strings.TrimSpace(line)] = true
	}
	var missing []string
	for _, entry := range wanted {
		if !present[entry] {
			missing = append(missing, entry)
		}
	}
	if len(missing) == 0 {
		return nil
	}

	_ = os.MkdirAll(filepath.Dir(excludePath), 0755)
	f, err := os.OpenFile(excludePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return err
	}
	defer f.Close()
	entry := "# Ringmaster\n" + strings.Join(missing, "\n") + "\n"
	if len(existing) > 0 && !strings.HasSuffix(string(existing), "\n") {
		entry = "\n" + entry
	}
	_, err = f.WriteString(entry)
	return err
}

// Trailer is one "Key: value" line in a commit message's trailer block.
type Trailer struct {
	Key, Value string
}

// CommitAll stages every change in dir and commits it with subject and
// trailers (e.g. Ringmaster-Task / Ringmaster-Automaton), so the history
// records which automaton produced each commit. It returns false when there
// was nothing to commit.
func CommitAll(ctx context.Context, dir, subject string, trailers []Trailer) (bool, error) {
	if _, err := RunGit(ctx, dir, "add", "-A"); err != nil {
		return false, err
	}
	if _, err := RunGit(ctx, dir, "diff", "--cached", "--quiet"); err == nil {
		return false, nil
	}
	args := []string{"commit", "-m", subject}
	if len(trailers) > 0 {
		var lines []string
		for _, t := range trailers {
			lines = append(lines, t.Key+": "+t.Value)
		}
		args = append(args, "-m", strings.Join(lines, "\n"))
	}
	if _, err := RunGit(ctx, dir, args...); err != nil {
		return false, err
	}
	return true, nil
}

// IsRepoRoot reports whether dir is the top level of its own git repository.
// A directory merely nested inside another repository (e.g. a project under
// examples/ of some other checkout) is not.
func IsRepoRoot(ctx context.Context, dir string) bool {
	out, err := RunGit(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return false
	}
	return samePath(strings.TrimSpace(out), dir)
}

// EnsureRepoRoot refuses to operate on a project that is not its own git
// repository, so task branches and merges never land in an enclosing repo.
func EnsureRepoRoot(ctx context.Context, projectRoot string) error {
	if IsRepoRoot(ctx, projectRoot) {
		return nil
	}
	if out, err := RunGit(ctx, projectRoot, "rev-parse", "--show-toplevel"); err == nil {
		return fmt.Errorf("project %s is nested inside git repository %s, not a repository of its own; run 'git init' in the project directory", projectRoot, strings.TrimSpace(out))
	}
	return fmt.Errorf("project %s is not a git repository; run 'ringmaster init' or 'git init' there", projectRoot)
}

// samePath reports whether a and b name the same file or directory, however
// each is spelled: through a symlink (macOS /tmp), or on Windows with forward
// slashes as git prints them, or as a short 8.3 name.
func samePath(a, b string) bool {
	if ia, err := os.Stat(a); err == nil {
		if ib, err := os.Stat(b); err == nil {
			return os.SameFile(ia, ib)
		}
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ra == rb
}

// CreateWorktree creates an isolated git worktree for taskID under .ringmaster/worktrees/Txx.
// It branches from baseRef (default "main", or "rm/<upstream>").
// It is fully idempotent: if worktree already exists, it is safely reused.
func CreateWorktree(ctx context.Context, projectRoot, taskID, baseRef string) (string, error) {
	return CreateWorktreeOn(ctx, projectRoot, taskID, "rm/"+taskID, baseRef)
}

// BranchExists reports whether the repository has a local branch of that name.
func BranchExists(ctx context.Context, projectRoot, branch string) bool {
	_, err := RunGit(ctx, projectRoot, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

// FreeBranchName returns desired when no branch has that name, and otherwise
// desired with the first free numeric suffix (feat/login-2, feat/login-3, ...).
// A task never takes over a branch that is already there, whether it is the
// user's own or an earlier task's.
func FreeBranchName(ctx context.Context, projectRoot, desired string) string {
	if !BranchExists(ctx, projectRoot, desired) {
		return desired
	}
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s-%d", desired, n)
		if !BranchExists(ctx, projectRoot, candidate) {
			return candidate
		}
	}
}

// CreateWorktreeOn is CreateWorktree for a task whose branch has its own name
// (e.g. "feat/link-store"). The worktree directory is still named after the task.
func CreateWorktreeOn(ctx context.Context, projectRoot, taskID, branchName, baseRef string) (string, error) {
	repoPath := projectRoot
	worktreesDir := WorktreesDir(projectRoot)
	targetDir := filepath.Join(worktreesDir, taskID)

	if baseRef == "" {
		baseRef = "main"
	}

	if err := EnsureRepoRoot(ctx, repoPath); err != nil {
		return "", err
	}
	if err := EnsureStateExcluded(ctx, repoPath); err != nil {
		return "", err
	}

	// Check if target worktree directory already exists
	if fi, err := os.Stat(targetDir); err == nil && fi.IsDir() {
		// Verify if it is recognized as a worktree by git. Git lists resolved
		// paths, so compare as paths: the project may sit under a symlink
		// (on macOS, anything in /tmp or /var).
		out, err := RunGit(ctx, repoPath, "worktree", "list", "--porcelain")
		if err == nil {
			for _, line := range strings.Split(out, "\n") {
				if listed, ok := strings.CutPrefix(line, "worktree "); ok && samePath(listed, targetDir) {
					return targetDir, nil
				}
			}
		}
	}

	_ = os.MkdirAll(worktreesDir, 0755)

	// Check if branch already exists
	branchExists := false
	out, err := RunGit(ctx, repoPath, "branch", "--list", branchName)
	if err == nil && strings.TrimSpace(out) != "" {
		branchExists = true
	}

	if branchExists {
		// Worktree using existing branch
		_, err = RunGit(ctx, repoPath, "worktree", "add", targetDir, branchName)
	} else {
		// Worktree with new branch from baseRef
		_, err = RunGit(ctx, repoPath, "worktree", "add", "-b", branchName, targetDir, baseRef)
	}

	if err != nil {
		return "", fmt.Errorf("failed to create worktree for %s: %w", taskID, err)
	}

	return targetDir, nil
}

// RemoveWorktree safely removes and prunes the worktree directory for taskID.
func RemoveWorktree(ctx context.Context, projectRoot, taskID string) error {
	repoPath := projectRoot
	targetDir := filepath.Join(WorktreesDir(projectRoot), taskID)

	// Remove worktree from git
	_, _ = RunGit(ctx, repoPath, "worktree", "remove", "--force", targetDir)
	_, _ = RunGit(ctx, repoPath, "worktree", "prune")

	// Ensure directory cleanup
	_ = os.RemoveAll(targetDir)
	return nil
}

// RestoreFromBase undoes a task's changes to files that already existed where
// its branch started (the merge base of the worktree's HEAD and baseRef) and
// that protect selects: modified ones get their old content back, deleted ones
// reappear. Files the task added are left alone. It returns the restored
// paths, slash-separated and sorted by git.
func RestoreFromBase(ctx context.Context, worktree, baseRef string, protect func(path string) bool) ([]string, error) {
	if baseRef == "" {
		baseRef = "main"
	}
	out, err := RunGit(ctx, worktree, "merge-base", "HEAD", baseRef)
	if err != nil {
		return nil, err
	}
	base := strings.TrimSpace(out)

	// Compares the base commit with the working tree, so it sees committed,
	// staged and unstaged changes alike. core.quotePath off keeps names literal.
	out, err = RunGit(ctx, worktree, "-c", "core.quotePath=false", "diff", "--name-status", "--no-renames", base, "--")
	if err != nil {
		return nil, err
	}
	var restore []string
	for _, line := range strings.Split(out, "\n") {
		status, file, ok := strings.Cut(line, "\t")
		if !ok || status == "A" {
			continue
		}
		if protect(file) {
			restore = append(restore, file)
		}
	}

	const batch = 100 // keep each command line short
	for i := 0; i < len(restore); i += batch {
		end := min(i+batch, len(restore))
		args := append([]string{"checkout", base, "--"}, restore[i:end]...)
		if _, err := RunGit(ctx, worktree, args...); err != nil {
			return nil, err
		}
	}
	return restore, nil
}
