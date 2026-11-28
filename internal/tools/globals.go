package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"strings"
	"time"

	"github.com/alex0esc/ceres/pkg/handles"
	"github.com/bwmarrin/discordgo"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
)

// all subagents needed for subagent tools
var subAgents map[string]handles.AgentHandle = nil

// sandboxOpTimeout is the fixed, ample timeout used by the lightweight sandbox
// operations (file read/edit, view_image, discord file reads) that don't need
// a user-tunable, potentially long-running timeout like bash.
const sandboxOpTimeout = 10 * time.Second

// used by all sandbox-related tools (bash, read_file, write_file).
var dockerClient *client.Client = nil

func SetSubagents(agents map[string]handles.AgentHandle) {
	subAgents = agents
}

func getSubagents() map[string]handles.AgentHandle {
	if subAgents == nil {
		log.Fatal("subagents have not been intialized!")
	}
	return subAgents
}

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

// runInContainer runs cmd via "bash -c" inside the given container using
// Docker's exec API and returns separated stdout/stderr plus the exit code.
// Reading of the exec's combined output stream is bound to ctx: if ctx is
// cancelled before the stream ends (e.g. the in-container timeout did not
// terminate the process for some reason, or the daemon connection hangs),
// the read is abandoned, the exec is killed as a best-effort fallback, and
// ctx.Err() is returned.
func runInContainer(ctx context.Context, containerName, cmd string) (stdout string, stderr string, exitCode int, err error) {
	if containerName == "" {
		return "", "", 0, fmt.Errorf("no sandbox container configured for this agent")
	}
	if dockerClient == nil {
		return "", "", 0, fmt.Errorf("not connected to docker daemon")
	}

	execConfig := container.ExecOptions{
		Cmd:          []string{"bash", "-c", cmd},
		AttachStdout: true,
		AttachStderr: true,
	}
	execCreateResp, err := dockerClient.ContainerExecCreate(ctx, containerName, execConfig)
	if err != nil {
		return "", "", 0, fmt.Errorf("failed to create exec: %w", err)
	}

	attachResp, err := dockerClient.ContainerExecAttach(ctx, execCreateResp.ID, container.ExecAttachOptions{})
	if err != nil {
		return "", "", 0, fmt.Errorf("failed to attach to exec: %w", err)
	}
	defer attachResp.Close()

	var stdoutBuf, stderrBuf bytes.Buffer
	readDone := make(chan error, 1)
	go func() {
		_, copyErr := demuxDockerStream(attachResp.Reader, &stdoutBuf, &stderrBuf)
		readDone <- copyErr
	}()

	select {
	case copyErr := <-readDone:
		if copyErr != nil && copyErr != io.EOF {
			return "", "", 0, fmt.Errorf("failed to read exec output: %w", copyErr)
		}
	case <-ctx.Done():
		attachResp.Close()
		killExecProcess(context.Background(), dockerClient, execCreateResp.ID)
		return stdoutBuf.String(), stderrBuf.String(), -1, fmt.Errorf("command timed out: %w", ctx.Err())
	}

	inspectResp, err := dockerClient.ContainerExecInspect(ctx, execCreateResp.ID)
	if err != nil {
		return "", "", 0, fmt.Errorf("failed to inspect exec result: %w", err)
	}
	return stdoutBuf.String(), stderrBuf.String(), inspectResp.ExitCode, nil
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

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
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
	if containerName == "" {
		return 0, fmt.Errorf("no sandbox container configured for this agent")
	}
	if dockerClient == nil {
		return 0, fmt.Errorf("not connected to docker daemon")
	}
	if maxBytes > 0 {
		dst = &limitedWriter{dst: dst, max: maxBytes}
	}

	execConfig := container.ExecOptions{
		Cmd:          []string{"cat", "--", path},
		AttachStdout: true,
		AttachStderr: true,
	}
	execCreateResp, err := dockerClient.ContainerExecCreate(ctx, containerName, execConfig)
	if err != nil {
		return 0, fmt.Errorf("failed to create exec: %w", err)
	}
	attachResp, err := dockerClient.ContainerExecAttach(ctx, execCreateResp.ID, container.ExecAttachOptions{})
	if err != nil {
		return 0, fmt.Errorf("failed to attach to exec: %w", err)
	}
	defer attachResp.Close()

	var stderr bytes.Buffer
	readDone := make(chan error, 1)
	var written int64
	go func() {
		var copyErr error
		written, copyErr = demuxDockerStream(attachResp.Reader, dst, &stderr)
		readDone <- copyErr
	}()

	select {
	case copyErr := <-readDone:
		if copyErr != nil && !errors.Is(copyErr, io.EOF) {
			return 0, fmt.Errorf("failed to read file from sandbox: %w", copyErr)
		}
	case <-ctx.Done():
		attachResp.Close()
		killExecProcess(context.Background(), dockerClient, execCreateResp.ID)
		return 0, fmt.Errorf("command timed out: %w", ctx.Err())
	}

	inspectResp, err := dockerClient.ContainerExecInspect(ctx, execCreateResp.ID)
	if err != nil {
		return 0, fmt.Errorf("failed to inspect exec result: %w", err)
	}
	if inspectResp.ExitCode != 0 {
		return 0, fmt.Errorf("cat exited with code %d: %s", inspectResp.ExitCode, strings.TrimSpace(stderr.String()))
	}
	return written, nil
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
	if containerName == "" {
		return 0, fmt.Errorf("no sandbox container configured for this agent")
	}
	if dockerClient == nil {
		return 0, fmt.Errorf("not connected to docker daemon")
	}

	// "$1" is the destination path; passing it as a positional argument
	// avoids any shell interpretation of the model-provided path.
	execConfig := container.ExecOptions{
		Cmd:          []string{"bash", "-c", `set -C; cat > "$1"`, "file_download", path},
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
	}
	execCreateResp, err := dockerClient.ContainerExecCreate(ctx, containerName, execConfig)
	if err != nil {
		return 0, fmt.Errorf("failed to create exec: %w", err)
	}
	attachResp, err := dockerClient.ContainerExecAttach(ctx, execCreateResp.ID, container.ExecAttachOptions{})
	if err != nil {
		return 0, fmt.Errorf("failed to attach to exec: %w", err)
	}
	defer attachResp.Close()

	var stderr bytes.Buffer
	readDone := make(chan error, 1)
	go func() {
		_, copyErr := demuxDockerStream(attachResp.Reader, io.Discard, &stderr)
		readDone <- copyErr
	}()

	// Draining stdout/stderr concurrently is required so a large upload can
	// never block on a full exec output buffer.
	var written int64
	var writeErr error
	writeDone := make(chan struct{})
	go func() {
		written, writeErr = io.Copy(attachResp.Conn, src)
		// Half-close stdin so cat sees EOF. HijackedResponse.CloseWrite is a
		// no-op if the underlying connection cannot signal half-close.
		_ = attachResp.CloseWrite()
		close(writeDone)
	}()

	select {
	case <-writeDone:
	case <-ctx.Done():
		attachResp.Close()
		killExecProcess(context.Background(), dockerClient, execCreateResp.ID)
		return 0, fmt.Errorf("command timed out: %w", ctx.Err())
	}

	select {
	case copyErr := <-readDone:
		if copyErr != nil && !errors.Is(copyErr, io.EOF) {
			return 0, fmt.Errorf("failed to read exec output: %w", copyErr)
		}
	case <-ctx.Done():
		attachResp.Close()
		killExecProcess(context.Background(), dockerClient, execCreateResp.ID)
		return 0, fmt.Errorf("command timed out: %w", ctx.Err())
	}

	inspectResp, err := dockerClient.ContainerExecInspect(ctx, execCreateResp.ID)
	if err != nil {
		return 0, fmt.Errorf("failed to inspect exec result: %w", err)
	}
	if inspectResp.ExitCode != 0 {
		return 0, fmt.Errorf("could not write %q (destination may already exist): %s",
			path, strings.TrimSpace(stderr.String()))
	}
	if writeErr != nil {
		return 0, fmt.Errorf("failed to write file to sandbox: %w", writeErr)
	}
	return written, nil
}

// discordMaxMessageLength is the maximum number of characters allowed per
// Discord message. Discord's hard limit is 2000 for normal messages (up to
// 4000 in some boosted contexts); we stay safely under that.
const discordMaxMessageLength = 1900

// sendChunked sends msg to the given channel, splitting it into multiple
// messages if it exceeds Discord's length limit.
func SendChunked(s *discordgo.Session, channelID, msg string) error {
	for _, chunk := range splitMessage(msg, discordMaxMessageLength) {
		if chunk == "" {
			continue
		}
		if _, err := s.ChannelMessageSend(channelID, chunk); err != nil {
			return fmt.Errorf("error while sending message to discord: %v", err)
		}
	}
	return nil
}

// splitMessage splits s into chunks of at most maxLen characters, preferring
// to break on newlines and, failing that, on spaces, so that words and lines
// aren't cut in the middle where possible.
func splitMessage(s string, maxLen int) []string {
	if len(s) <= maxLen {
		return []string{s}
	}

	var chunks []string
	for len(s) > maxLen {
		limit := maxLen

		// try to break on the last newline within the limit
		splitAt := -1
		if idx := lastIndexInRange(s, "\n", limit); idx > 0 {
			splitAt = idx + 1 // include the newline in the current chunk
		} else if idx := lastIndexInRange(s, " ", limit); idx > 0 {
			splitAt = idx + 1 // include the space in the current chunk
		} else {
			splitAt = limit // hard cut, no good break point found
		}

		chunks = append(chunks, s[:splitAt])
		s = s[splitAt:]
	}
	if len(s) > 0 {
		chunks = append(chunks, s)
	}
	return chunks
}

// lastIndexInRange returns the last index of sep within s[:limit], or -1 if
// not found.
func lastIndexInRange(s, sep string, limit int) int {
	if limit > len(s) {
		limit = len(s)
	}
	return strings.LastIndex(s[:limit], sep)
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
