package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/objectstore"
)

// Bailian has NO OpenAI-compatible /v1/images/generations endpoint, so this
// intentionally bypasses sub2api and talks to DashScope directly with the
// operator-provided key. Env contract:
//
//	DASHSCOPE_API_KEY   required — Bailian API key; absent = unconfigured
//	                    (callers must keep the legacy 503 text in that case)
//	DASHSCOPE_BASE_URL  optional — default https://dashscope.aliyuncs.com
//	IMAGE_GEN_MODEL     optional — default qwen-image-3.0
const (
	defaultDashScopeBaseURL = "https://dashscope.aliyuncs.com"
	defaultImageGenModel    = "qwen-image-3.0"
	imageGenTimeout         = 180 * time.Second
	imageDownloadTimeout    = 60 * time.Second
)

// imageGenSize maps the CLI --size flag to DashScope size strings.
func imageGenSize(size string) string {
	switch strings.ToLower(strings.TrimSpace(size)) {
	case "wide":
		return "1664*928"
	case "tall":
		return "928*1664"
	default:
		return "1328*1328"
	}
}

func imageGenConfig() (apiKey, baseURL, model string) {
	return os.Getenv("DASHSCOPE_API_KEY"),
		firstNonEmpty(os.Getenv("DASHSCOPE_BASE_URL"), defaultDashScopeBaseURL),
		firstNonEmpty(os.Getenv("IMAGE_GEN_MODEL"), defaultImageGenModel)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

type dashScopeImageContent struct {
	Type  string `json:"type"`
	Image string `json:"image"`
}

type dashScopeImageMessage struct {
	Content []dashScopeImageContent `json:"content"`
}

type dashScopeImageChoice struct {
	Message dashScopeImageMessage `json:"message"`
}

type dashScopeImageOutput struct {
	Choices []dashScopeImageChoice `json:"choices"`
}

type dashScopeImageResponse struct {
	Output dashScopeImageOutput `json:"output"`
}

// parseDashScopeImageURL extracts the first generated image URL from a
// multimodal-generation response body. Pure function — unit-tested.
func parseDashScopeImageURL(body []byte) (string, error) {
	var res dashScopeImageResponse
	if err := json.Unmarshal(body, &res); err != nil {
		return "", fmt.Errorf("decode image response: %w", err)
	}
	for _, c := range res.Output.Choices {
		for _, item := range c.Message.Content {
			if item.Type == "image" && item.Image != "" {
				return item.Image, nil
			}
		}
	}
	return "", fmt.Errorf("no image in generation response: %s", truncateForError(body))
}

func truncateForError(body []byte) string {
	s := strings.ReplaceAll(string(body), "\n", " ")
	if len(s) > 300 {
		return s[:300] + "…"
	}
	return s
}

// GenerateImage calls DashScope multimodal-generation and downloads the
// resulting image bytes. Returns the bytes and MIME type.
func GenerateImage(ctx context.Context, prompt, size string) ([]byte, string, error) {
	apiKey, baseURL, model := imageGenConfig()
	if apiKey == "" {
		return nil, "", fmt.Errorf("image generation not configured on this host")
	}
	if strings.TrimSpace(prompt) == "" {
		return nil, "", fmt.Errorf("image generate requires a prompt")
	}
	reqBody, _ := json.Marshal(map[string]any{
		"model": model,
		"input": map[string]any{
			"messages": []any{
				map[string]any{
					"role":    "user",
					"content": []any{map[string]any{"text": prompt}},
				},
			},
		},
		"parameters": map[string]any{"size": imageGenSize(size), "n": 1},
	})
	genCtx, cancel := context.WithTimeout(ctx, imageGenTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(genCtx, http.MethodPost,
		strings.TrimRight(baseURL, "/")+"/api/v1/services/aigc/multimodal-generation/generation",
		bytes.NewReader(reqBody))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("image request: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, "", fmt.Errorf("read image response: %w", err)
	}
	if resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("image request failed (HTTP %d): %s", resp.StatusCode, truncateForError(raw))
	}
	imgURL, err := parseDashScopeImageURL(raw)
	if err != nil {
		return nil, "", err
	}
	dlCtx, dlCancel := context.WithTimeout(ctx, imageDownloadTimeout)
	defer dlCancel()
	dlReq, err := http.NewRequestWithContext(dlCtx, http.MethodGet, imgURL, nil)
	if err != nil {
		return nil, "", err
	}
	dlResp, err := http.DefaultClient.Do(dlReq)
	if err != nil {
		return nil, "", fmt.Errorf("download image: %w", err)
	}
	defer dlResp.Body.Close()
	if dlResp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("download image: HTTP %d", dlResp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(dlResp.Body, int64(objectstore.MaxAttachmentBytes)+1))
	if err != nil {
		return nil, "", fmt.Errorf("read image bytes: %w", err)
	}
	if len(data) == 0 {
		return nil, "", fmt.Errorf("downloaded image is empty")
	}
	mime := strings.TrimSpace(strings.SplitN(dlResp.Header.Get("Content-Type"), ";", 2)[0])
	if mime == "" {
		mime = "image/png"
	}
	return data, mime, nil
}

// stripImageGenFlags removes image-command flags that stripReplyFlags does
// not know (--json, --as <id>) so they never leak into the prompt.
func stripImageGenFlags(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if args[i] == "--json" {
			continue
		}
		if args[i] == "--as" {
			i++
			continue
		}
		out = append(out, args[i])
	}
	return out
}

// cliImageGenerate runs the generation, materializes the bytes as an
// attachment, and renders the CLI result. asJSON controls the shape.
func cliImageGenerate(ctx context.Context, s *Store, prompt, size string, asJSON bool) (CliResult, error) {
	data, mime, err := GenerateImage(ctx, prompt, size)
	if err != nil {
		return CliResult{Text: "generate image: " + err.Error(), ExitCode: 1}, nil
	}
	filename := fmt.Sprintf("generated-%d.png", time.Now().UnixNano())
	att, err := materializeBytes(ctx, s, data, filename, mime)
	if err != nil {
		return CliResult{Text: "generate image: " + err.Error(), ExitCode: 1}, nil
	}
	if asJSON {
		raw, _ := json.Marshal(map[string]any{"ok": true, "prompt": prompt, "attachment": att})
		return CliResult{Text: string(raw), ExitCode: 0, Ok: true}, nil
	}
	return CliResult{
		Text:     fmt.Sprintf("generated %s (%d bytes, %s) — attached as %s", filename, len(data), mime, att["url"]),
		ExitCode: 0, Ok: true,
	}, nil
}
