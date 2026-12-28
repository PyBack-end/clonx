// Command clonx-mcp exposes ClonX through the MCP stdio transport.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/PyBack-end/clonx/browser"
	"github.com/PyBack-end/clonx/cloner"
	"github.com/PyBack-end/clonx/mirror"
)

var version = "dev"

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type response struct {
	JSONRPC string      `json:"jsonrpc"`
	ID      interface{} `json:"id,omitempty"`
	Result  interface{} `json:"result,omitempty"`
	Error   interface{} `json:"error,omitempty"`
}

func main() {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 16*1024*1024)
	writer := bufio.NewWriter(os.Stdout)
	defer writer.Flush()
	for scanner.Scan() {
		var req request
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			_ = write(writer, response{JSONRPC: "2.0", Error: map[string]interface{}{"code": -32700, "message": "parse error"}})
			continue
		}
		if len(req.ID) == 0 {
			handleNotification(req)
			continue
		}
		resp := handle(req)
		if err := write(writer, resp); err != nil {
			return
		}
	}
}

func write(w *bufio.Writer, v response) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err = w.Write(append(data, '\n')); err != nil {
		return err
	}
	return w.Flush()
}

func handleNotification(req request) {
	// Notifications such as notifications/initialized intentionally have no response.
}

func handle(req request) response {
	var id interface{}
	_ = json.Unmarshal(req.ID, &id)
	ok := func(result interface{}) response { return response{JSONRPC: "2.0", ID: id, Result: result} }
	fail := func(code int, message string) response {
		return response{JSONRPC: "2.0", ID: id, Error: map[string]interface{}{"code": code, "message": message}}
	}
	switch req.Method {
	case "initialize":
		return ok(map[string]interface{}{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]interface{}{"tools": map[string]interface{}{}},
			"serverInfo":      map[string]string{"name": "clonx", "version": version},
		})
	case "ping":
		return ok(map[string]interface{}{})
	case "tools/list":
		return ok(map[string]interface{}{"tools": []interface{}{map[string]interface{}{
			"name":        "mirror_website",
			"description": "Mirror a website that the user owns or has explicit permission to copy. Does not recover backend APIs, databases, authentication, or server-side code. Requires explicit authorization confirmation.",
			"inputSchema": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"url":        map[string]interface{}{"type": "string", "description": "HTTP or HTTPS website URL"},
					"authorized": map[string]interface{}{"type": "boolean", "description": "Must be true only after the user confirms they own or may copy this site"},
					"render":     map[string]interface{}{"type": "boolean", "description": "Use headless Chrome for client-rendered sites"},
					"max_pages":  map[string]interface{}{"type": "integer", "minimum": 1, "maximum": 500},
				},
				"required":             []string{"url", "authorized"},
				"additionalProperties": false,
			},
		}}})
	case "tools/call":
		var params struct {
			Name      string `json:"name"`
			Arguments struct {
				URL        string `json:"url"`
				Authorized bool   `json:"authorized"`
				Render     bool   `json:"render"`
				MaxPages   int    `json:"max_pages"`
			} `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return fail(-32602, "invalid tool arguments")
		}
		if params.Name != "mirror_website" {
			return fail(-32602, "unknown tool")
		}
		result, err := mirrorWebsite(params.Arguments.URL, params.Arguments.Authorized, params.Arguments.Render, params.Arguments.MaxPages)
		if err != nil {
			return ok(map[string]interface{}{"isError": true, "content": []interface{}{map[string]string{"type": "text", "text": err.Error()}}})
		}
		text, _ := json.MarshalIndent(result, "", "  ")
		return ok(map[string]interface{}{"content": []interface{}{map[string]string{"type": "text", "text": string(text)}}})
	default:
		return fail(-32601, "method not found")
	}
}

func mirrorWebsite(rawURL string, authorized, render bool, maxPages int) (interface{}, error) {
	if !authorized {
		return nil, errors.New("permission denied: user authorization is required")
	}
	if strings.TrimSpace(rawURL) == "" {
		return nil, errors.New("url is required")
	}
	if !strings.Contains(rawURL, "://") {
		rawURL = "https://" + rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("invalid URL: only http and https are supported")
	}
	if maxPages == 0 {
		maxPages = 100
	}
	if maxPages < 1 || maxPages > 500 {
		return nil, errors.New("max_pages must be between 1 and 500")
	}
	root := os.Getenv("CLONX_OUTPUT_DIR")
	if root == "" {
		root = "clones"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if render {
		// Chrome makes its own connections, so only the start host can be checked.
		if err := mirror.CheckPublicHost(ctx, u.Hostname()); err != nil {
			return nil, err
		}
		result, err := cloner.NewCloner(root).MirrorSite(ctx, u.Hostname(), u.String(), cloner.MirrorOptions{MaxPages: maxPages, MaxDepth: 3, Workers: 6})
		browser.Get().Close()
		if err != nil {
			return nil, err
		}
		return result, nil
	}
	folder, err := mirror.FolderName(u.Hostname())
	if err != nil {
		return nil, err
	}
	dest := filepath.Join(root, folder)
	result, err := mirror.Mirror(ctx, u.String(), dest, mirror.Options{MaxPages: maxPages, Workers: 6, PublicOnly: true})
	if err != nil {
		return nil, err
	}
	return result, nil
}
