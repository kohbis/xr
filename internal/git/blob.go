package git

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/kohbis/xr/internal/telemetry"
)

// Blob is a file as a commit recorded it.
type Blob struct {
	Path string // relative to the directory it was listed from, slash-separated
	Hash string
}

// ListBlobs returns the regular files of the commit rev names. Like ListFiles
// it covers repoPath and what is below it. Symbolic links and submodules are
// left out: what a commit records for them is a path or a commit, not a file.
func ListBlobs(ctx context.Context, repoPath, rev string) ([]Blob, error) {
	out, err := RunOutputOK(ctx, repoPath, []int{1}, "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return nil, fmt.Errorf("no commit named %q", rev)
		}
		return nil, fmt.Errorf("resolving %q: %w", rev, withStderr(err))
	}
	out, err = RunOutput(ctx, repoPath, "ls-tree", "-r", "-z", strings.TrimSpace(string(out)))
	if err != nil {
		return nil, fmt.Errorf("listing files of %q: %w", rev, withStderr(err))
	}

	var blobs []Blob
	for _, entry := range strings.Split(string(out), "\x00") {
		// "<mode> <type> <hash>\t<path>"
		meta, path, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 || !strings.HasPrefix(fields[0], "100") {
			continue
		}
		blobs = append(blobs, Blob{Path: path, Hash: fields[2]})
	}
	return blobs, nil
}

// ReadBlobs calls fn with the content of each blob, in order. One git process
// serves them all, and only one content is held at a time.
func ReadBlobs(ctx context.Context, repoPath string, blobs []Blob, fn func(b Blob, content []byte)) error {
	if len(blobs) == 0 {
		return nil
	}
	var hashes strings.Builder
	for _, b := range blobs {
		hashes.WriteString(b.Hash + "\n")
	}
	var stderr strings.Builder
	cmd := exec.Command("git", "cat-file", "--batch")
	cmd.Dir = repoPath
	cmd.Stdin = strings.NewReader(hashes.String())
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	_, end := telemetry.StartProcess(ctx, cmd)
	if err := cmd.Start(); err != nil {
		end(err)
		return fmt.Errorf("git cat-file: %w", err)
	}

	readErr := readBatch(bufio.NewReader(stdout), blobs, fn)
	// Closing first lets git stop when reading ended early.
	_ = stdout.Close()
	err = cmd.Wait()
	if err == nil {
		err = readErr
	}
	end(err)
	if err == nil {
		return nil
	}
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		return fmt.Errorf("git cat-file: %s", msg)
	}
	if readErr != nil {
		err = readErr // says more than the broken pipe that followed it
	}
	return fmt.Errorf("git cat-file: %w", err)
}

// readBatch parses `git cat-file --batch` output: for each object a
// "<hash> <type> <size>" line, the content, and a newline.
func readBatch(r *bufio.Reader, blobs []Blob, fn func(b Blob, content []byte)) error {
	for _, b := range blobs {
		header, err := r.ReadString('\n')
		if err != nil {
			return fmt.Errorf("reading %s: %w", b.Path, err)
		}
		var hash, kind string
		var size int
		if _, err := fmt.Sscanf(header, "%s %s %d\n", &hash, &kind, &size); err != nil {
			return fmt.Errorf("reading %s: unexpected answer %q", b.Path, strings.TrimSpace(header))
		}
		content := make([]byte, size+1)
		if _, err := io.ReadFull(r, content); err != nil {
			return fmt.Errorf("reading %s: %w", b.Path, err)
		}
		fn(b, content[:size])
	}
	return nil
}

// withStderr puts what git printed in place of a bare "exit status N".
func withStderr(err error) error {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if msg := strings.TrimSpace(string(exitErr.Stderr)); msg != "" {
			return errors.New(msg)
		}
	}
	return err
}
