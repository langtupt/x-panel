package aiguard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"xpanel/apps/api/internal/aiscan"
)

// ClaudeEndpoint overrides the API address in end-to-end tests.
var ClaudeEndpoint = os.Getenv("XPANEL_ANTHROPIC_ENDPOINT")

func askClaude(ctx context.Context, key, model, system, user string) (string, int64, int64, error) {
	opts := []option.RequestOption{option.WithAPIKey(key)}
	if ClaudeEndpoint != "" {
		opts = append(opts, option.WithBaseURL(ClaudeEndpoint))
	}
	client := anthropic.NewClient(opts...)
	p := anthropic.BetaMessageNewParams{
		Model:     model,
		MaxTokens: 16000,
		System:    []anthropic.BetaTextBlockParam{{Text: system}},
		Messages:  []anthropic.BetaMessageParam{anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(user))},
		OutputConfig: anthropic.BetaOutputConfigParam{Effort: anthropic.BetaOutputConfigEffortMedium,
			Format: anthropic.BetaJSONOutputFormatParam{Schema: schema}},
	}
	if model != "claude-haiku-5-5" {
		// Attack traces can trip the safety classifiers: another model answers then.
		p.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
		p.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
	}
	res, err := client.Beta.Messages.New(ctx, p)
	if err != nil {
		var ae *anthropic.Error
		if errors.As(err, &ae) {
			switch ae.StatusCode {
			case http.StatusUnauthorized, http.StatusForbidden:
				return "", 0, 0, errors.New("Claude: API key không hợp lệ hoặc không có quyền")
			case http.StatusTooManyRequests:
				return "", 0, 0, errors.New("Claude: vượt giới hạn sử dụng, thử lại sau")
			}
			return "", 0, 0, fmt.Errorf("Claude: lỗi HTTP %d: %s", ae.StatusCode, clip(claudeError(ae.RawJSON()), 300))
		}
		return "", 0, 0, fmt.Errorf("không gọi được Claude: %w", err)
	}
	in := res.Usage.InputTokens + res.Usage.CacheCreationInputTokens + res.Usage.CacheReadInputTokens
	out := res.Usage.OutputTokens
	if res.StopReason != anthropic.BetaStopReasonEndTurn {
		if res.StopReason == anthropic.BetaStopReasonRefusal {
			return "", in, out, errors.New("Claude từ chối phân tích sự cố này")
		}
		return "", in, out, fmt.Errorf("Claude dừng giữa chừng (%s)", res.StopReason)
	}
	text := ""
	for _, b := range res.Content {
		if t, ok := b.AsAny().(anthropic.BetaTextBlock); ok {
			text = t.Text // the answer is the last text block
		}
	}
	return text, in, out, nil
}

func claudeError(raw string) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(raw), &e) == nil && e.Error.Message != "" {
		return e.Error.Message
	}
	return raw
}

func askOpenAI(ctx context.Context, key, model, system, user string) (string, int64, int64, error) {
	body, err := json.Marshal(map[string]any{
		"model": model,
		"response_format": map[string]any{"type": "json_schema",
			"json_schema": map[string]any{"name": "incident_report", "strict": true, "schema": schema}},
		"messages": []map[string]string{{"role": "system", "content": system}, {"role": "user", "content": user}},
	})
	if err != nil {
		return "", 0, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, aiscan.Endpoint+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", 0, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", 0, 0, fmt.Errorf("không gọi được OpenAI: %w", err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	var out struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content string `json:"content"`
				Refusal string `json:"refusal"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			In  int64 `json:"prompt_tokens"`
			Out int64 `json:"completion_tokens"`
		} `json:"usage"`
	}
	_ = json.Unmarshal(raw, &out)
	if res.StatusCode != http.StatusOK {
		msg := out.Error.Message
		if msg == "" {
			msg = res.Status
		}
		return "", 0, 0, fmt.Errorf("OpenAI: %s", clip(msg, 300))
	}
	if len(out.Choices) == 0 {
		return "", out.Usage.In, out.Usage.Out, errors.New("OpenAI trả về dữ liệu không hợp lệ")
	}
	c := out.Choices[0]
	if c.Message.Refusal != "" {
		return "", out.Usage.In, out.Usage.Out, errors.New("OpenAI từ chối phân tích sự cố này")
	}
	return c.Message.Content, out.Usage.In, out.Usage.Out, nil
}
