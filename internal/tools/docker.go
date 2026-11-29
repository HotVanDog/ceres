package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
)

// used by all sandbox-related tools (bash, read_file, write_file).
var dockerClient *client.Client = nil

// InitDockerClient always attempts to connect to the Docker daemon. If the
// daemon is unreachable (e.g. Docker is not installed on this host) it logs a
// warning and leaves the client nil, so Ceres still starts; sandbox tools then
// report "not connected to docker daemon" per call.
func InitDockerClient(host string) error {
	opts := []client.Opt{client.WithAPIVersionNegotiation()}

	if host != "" {
		opts = append(opts, client.WithHost(host))
	}

	cli, err := client.NewClientWithOpts(opts...)
	if err != nil {
		slog.Warn("failed to create docker client; sandbox tools will be unavailable", "error", err)
		return nil
	}

	pingCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := cli.Ping(pingCtx); err != nil {
		slog.Warn("could not connect to docker daemon; sandbox tools will be unavailable", "error", err)
		cli.Close()
		return nil
	}

	dockerClient = cli
	return nil
}

func CloseDockerClient() {
	if dockerClient != nil {
		dockerClient.Close()
		dockerClient = nil
	}
}

// execGuards rejects a call before any Docker API work happens.
func execGuards(containerName string) error {
	if containerName == "" {
		return fmt.Errorf("no sandbox container configured for this agent")
	}
	if dockerClient == nil {
		return fmt.Errorf("not connected to docker daemon")
	}
	return nil
}

// execAttach creates one exec and attaches to it. The caller must close the
// returned response.
func execAttach(ctx context.Context, containerName string, cfg container.ExecOptions) (string, types.HijackedResponse, error) {
	created, err := dockerClient.ContainerExecCreate(ctx, containerName, cfg)
	if err != nil {
		return "", types.HijackedResponse{}, fmt.Errorf("failed to create exec: %w", err)
	}

	attached, err := dockerClient.ContainerExecAttach(ctx, created.ID, container.ExecAttachOptions{})
	if err != nil {
		return "", types.HijackedResponse{}, fmt.Errorf("failed to attach to exec: %w", err)
	}
	return created.ID, attached, nil
}

// readOutcome is the result of demuxing one attached exec stream.
type readOutcome struct {
	Written  int64
	TimedOut bool
	Err      error
}

// startExecRead demuxes the attached stream into stdout/stderr immediately, so
// feeding a large stdin upload can never block on a full exec output buffer.
// The returned channel carries the outcome; on cancellation the attach is
// closed and the exec is killed as a best-effort fallback.
func startExecRead(ctx context.Context, execID string, resp *types.HijackedResponse, stdout, stderr io.Writer) <-chan readOutcome {
	out := make(chan readOutcome, 1)
	go func() {
		readDone := make(chan error, 1)
		var written int64
		go func() {
			var copyErr error
			written, copyErr = demuxDockerStream(resp.Reader, stdout, stderr)
			readDone <- copyErr
		}()

		select {
		case copyErr := <-readDone:
			if copyErr != nil && !errors.Is(copyErr, io.EOF) {
				out <- readOutcome{Written: written, Err: fmt.Errorf("failed to read exec output: %w", copyErr)}
				return
			}
			out <- readOutcome{Written: written}
		case <-ctx.Done():
			resp.Close()
			killExecProcess(context.Background(), dockerClient, execID)
			out <- readOutcome{Written: written, TimedOut: true, Err: fmt.Errorf("command timed out: %w", ctx.Err())}
		}
	}()
	return out
}

// execFinish inspects a finished exec and returns its exit code.
func execFinish(ctx context.Context, execID string) (int, error) {
	inspectResp, err := dockerClient.ContainerExecInspect(ctx, execID)
	if err != nil {
		return 0, fmt.Errorf("failed to inspect exec result: %w", err)
	}
	return inspectResp.ExitCode, nil
}

// runInContainer runs cmd via "bash -c" inside the given container using
// Docker's exec API and returns separated stdout/stderr plus the exit code.
// Reading of the exec's combined output stream is bound to ctx: if ctx is
// cancelled before the stream ends (e.g. the in-container timeout did not
// terminate the process for some reason, or the daemon connection hangs),
// the read is abandoned, the exec is killed as a best-effort fallback, and
// the output read so far is returned together with ctx.Err().
func runInContainer(ctx context.Context, containerName, cmd string) (stdout string, stderr string, exitCode int, err error) {
	if err := execGuards(containerName); err != nil {
		return "", "", 0, err
	}

	execConfig := container.ExecOptions{
		Cmd:          []string{"bash", "-c", cmd},
		AttachStdout: true,
		AttachStderr: true,
	}
	id, resp, err := execAttach(ctx, containerName, execConfig)
	if err != nil {
		return "", "", 0, err
	}
	defer resp.Close()

	var stdoutBuf, stderrBuf bytes.Buffer
	out := <-startExecRead(ctx, id, &resp, &stdoutBuf, &stderrBuf)
	if out.Err != nil {
		if out.TimedOut {
			return stdoutBuf.String(), stderrBuf.String(), -1, out.Err
		}
		return "", "", 0, out.Err
	}

	exitCode, err = execFinish(ctx, id)
	if err != nil {
		return "", "", 0, err
	}
	return stdoutBuf.String(), stderrBuf.String(), exitCode, nil
}

// killExecProcess is a best-effort fallback that terminates the process
// backing execID by inspecting its PID and issuing a SIGKILL inside the
// container. Errors are intentionally ignored.
func killExecProcess(ctx context.Context, cli *client.Client, execID string) {
	inspectResp, err := cli.ContainerExecInspect(ctx, execID)
	if err != nil || inspectResp.Pid == 0 {
		return
	}
	killExec, err := cli.ContainerExecCreate(ctx, inspectResp.ContainerID, container.ExecOptions{
		Cmd: []string{"kill", "-9", fmt.Sprintf("%d", inspectResp.Pid)},
	})
	if err != nil {
		return
	}
	_ = cli.ContainerExecStart(ctx, killExec.ID, container.ExecStartOptions{})
}

// demuxDockerStream splits Docker's multiplexed exec stream (stdcopy format)
// into separate stdout/stderr writers.
func demuxDockerStream(reader io.Reader, stdout, stderr io.Writer) (int64, error) {
	return stdcopy.StdCopy(stdout, stderr, reader)
}

// noSizeLimit disables the byte cap of streamFileFromContainer, e.g. for
// artifacts that may be several gigabytes large.
const noSizeLimit int64 = 0

// streamFileFromContainer copies a file out of the sandbox into dst without
// buffering it in memory. maxBytes caps the amount of data copied; values <= 0
// mean no limit. The cap applies while streaming, so an oversized file is
// aborted instead of being fully written into dst.
func streamFileFromContainer(ctx context.Context, containerName, path string, dst io.Writer, maxBytes int64) (int64, error) {
	if strings.TrimSpace(path) == "" {
		return 0, fmt.Errorf("path must not be empty")
	}
	if err := execGuards(containerName); err != nil {
		return 0, err
	}
	if maxBytes > 0 {
		dst = &limitedWriter{dst: dst, max: maxBytes}
	}

	execConfig := container.ExecOptions{
		Cmd:          []string{"cat", "--", path},
		AttachStdout: true,
		AttachStderr: true,
	}
	id, resp, err := execAttach(ctx, containerName, execConfig)
	if err != nil {
		return 0, err
	}
	defer resp.Close()

	var stderr bytes.Buffer
	out := <-startExecRead(ctx, id, &resp, dst, &stderr)
	if out.Err != nil {
		return 0, out.Err
	}

	exitCode, err := execFinish(ctx, id)
	if err != nil {
		return 0, err
	}
	if exitCode != 0 {
		return 0, fmt.Errorf("cat exited with code %d: %s", exitCode, strings.TrimSpace(stderr.String()))
	}
	return out.Written, nil
}

// streamFileToContainer copies src into a file inside the sandbox container
// without buffering it in memory. The shell runs with noclobber enabled
// (set -C), so the redirection fails if the destination already exists instead
// of silently overwriting it. Doing the check in the redirection itself keeps
// it race-free between validation and write.
func streamFileToContainer(ctx context.Context, containerName, path string, src io.Reader) (int64, error) {
	if strings.TrimSpace(path) == "" {
		return 0, fmt.Errorf("path must not be empty")
	}
	if err := execGuards(containerName); err != nil {
		return 0, err
	}

	// "$1" is the destination path; passing it as a positional argument
	// avoids any shell interpretation of the model-provided path.
	execConfig := container.ExecOptions{
		Cmd:          []string{"bash", "-c", `set -C; cat > "$1"`, "file_download", path},
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
	}
	id, resp, err := execAttach(ctx, containerName, execConfig)
	if err != nil {
		return 0, err
	}
	defer resp.Close()

	var stderr bytes.Buffer
	readCh := startExecRead(ctx, id, &resp, io.Discard, &stderr)

	// Draining stdout/stderr concurrently with the upload is required so a
	// large upload can never block on a full exec output buffer.
	var written int64
	var writeErr error
	writeDone := make(chan struct{})
	go func() {
		written, writeErr = io.Copy(resp.Conn, src)
		// Half-close stdin so cat sees EOF. HijackedResponse.CloseWrite is a
		// no-op if the underlying connection cannot signal half-close.
		_ = resp.CloseWrite()
		close(writeDone)
	}()

	select {
	case <-writeDone:
	case <-ctx.Done():
		resp.Close()
		killExecProcess(context.Background(), dockerClient, id)
		return 0, fmt.Errorf("command timed out: %w", ctx.Err())
	}

	out := <-readCh
	if out.Err != nil {
		return 0, out.Err
	}

	exitCode, err := execFinish(ctx, id)
	if err != nil {
		return 0, err
	}
	if exitCode != 0 {
		return 0, fmt.Errorf("could not write %q (destination may already exist): %s",
			path, strings.TrimSpace(stderr.String()))
	}
	if writeErr != nil {
		return 0, fmt.Errorf("failed to write file to sandbox: %w", writeErr)
	}
	return written, nil
}

// limitedWriter fails as soon as more than max bytes would be written. It is
// applied inside streamFileFromContainer when a caller sets a size cap, so the
// transfer stops early instead of trusting a separate stat call.
type limitedWriter struct {
	dst io.Writer
	max int64
	n   int64
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if w.n+int64(len(p)) > w.max {
		return 0, fmt.Errorf("file exceeds the configured limit of %d bytes", w.max)
	}
	n, err := w.dst.Write(p)
	w.n += int64(n)
	return n, err
}
