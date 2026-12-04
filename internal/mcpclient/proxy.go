package mcpclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/beardedparrott/orchicon/internal/procwin"
)

// RunStdioDedupeProxy spawns cmdArgs as a stdio MCP child process, forwards stdin/stderr
// verbatim, and deduplicates duplicate tool names in JSON-RPC tools/list responses on stdout.
//
// Some third-party MCP servers (e.g. unity mcp) emit multiple tools with the same name in
// tools/list, which causes ACP runtimes like agy to fail executor construction with
// "tool name conflict: multiple tools resolved with name ...".
func RunStdioDedupeProxy(ctx context.Context, cmdArgs []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(cmdArgs) == 0 || cmdArgs[0] == "" {
		return errors.New("mcp-proxy: target command is required")
	}

	cmd := procwin.CommandContext(ctx, cmdArgs[0], cmdArgs[1:]...)
	cmd.Stdin = stdin
	cmd.Stderr = stderr

	childOut, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("mcp-proxy: stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("mcp-proxy: start %q: %w", cmdArgs[0], err)
	}

	reader := bufio.NewReaderSize(childOut, 64*1024)
	var readErr error
	for {
		line, rerr := reader.ReadBytes('\n')
		if len(line) > 0 {
			out := DedupeToolsListLine(line, stderr)
			if _, werr := stdout.Write(out); werr != nil {
				readErr = fmt.Errorf("mcp-proxy: write stdout: %w", werr)
				break
			}
		}
		if rerr != nil {
			if !errors.Is(rerr, io.EOF) {
				readErr = fmt.Errorf("mcp-proxy: read child stdout: %w", rerr)
			}
			break
		}
	}

	waitErr := cmd.Wait()
	if readErr != nil {
		return readErr
	}
	return waitErr
}

// DedupeToolsListLine inspects one newline-terminated JSON-RPC line. If it is a tools/list
// response with duplicate tool names in result.tools, it keeps the first occurrence of each
// name and returns the re-encoded line (preserving any trailing newline). Otherwise it returns
// line verbatim.
func DedupeToolsListLine(line []byte, stderr io.Writer) []byte {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return line
	}

	// Fast pre-check so non-tools/list responses avoid full unmarshal.
	if !bytes.Contains(trimmed, []byte(`"tools"`)) {
		return line
	}

	var msg map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &msg); err != nil {
		return line
	}
	if _, hasMethod := msg["method"]; hasMethod {
		return line
	}
	rawResult, ok := msg["result"]
	if !ok {
		return line
	}

	var result map[string]json.RawMessage
	if err := json.Unmarshal(rawResult, &result); err != nil {
		return line
	}
	rawTools, ok := result["tools"]
	if !ok {
		return line
	}

	var tools []json.RawMessage
	if err := json.Unmarshal(rawTools, &tools); err != nil {
		return line
	}

	seen := make(map[string]bool, len(tools))
	deduped := make([]json.RawMessage, 0, len(tools))
	dropped := 0
	for _, rawTool := range tools {
		var meta struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(rawTool, &meta); err == nil && meta.Name != "" {
			if seen[meta.Name] {
				dropped++
				continue
			}
			seen[meta.Name] = true
		}
		deduped = append(deduped, rawTool)
	}

	if dropped == 0 {
		return line
	}

	if stderr != nil {
		_, _ = fmt.Fprintf(stderr, "mcp-proxy: dropped %d duplicate tool(s) from tools/list\n", dropped)
	}

	newTools, err := json.Marshal(deduped)
	if err != nil {
		return line
	}
	result["tools"] = newTools
	newResult, err := json.Marshal(result)
	if err != nil {
		return line
	}
	msg["result"] = newResult
	out, err := json.Marshal(msg)
	if err != nil {
		return line
	}
	if bytes.HasSuffix(line, []byte("\n")) {
		out = append(out, '\n')
	}
	return out
}
