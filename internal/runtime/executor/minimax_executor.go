package executor

import (
	"context"
	"net/http"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
)

// MiniMaxExecutor serves MiniMax credentials across image generation and
// multi-protocol text endpoints (OpenAI Chat Completions, Responses, and Anthropic Messages).
type MiniMaxExecutor struct {
	*OpenAICompatExecutor
	multi *CNMultiProtocolExecutor
}

// NewMiniMaxExecutor creates an executor bound to a provider key.
func NewMiniMaxExecutor(provider string, cfg *config.Config) *MiniMaxExecutor {
	if strings.TrimSpace(provider) == "" {
		provider = registry.ImageProviderMiniMax
	}
	return &MiniMaxExecutor{
		OpenAICompatExecutor: NewOpenAICompatExecutor(provider, cfg),
		multi:                newCNMultiProtocolExecutor(provider, config.DefaultMiniMaxBaseURL, cfg),
	}
}

// Execute routes image requests to the image endpoint and text requests to the multi-protocol router.
func (e *MiniMaxExecutor) Execute(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	if strings.TrimSpace(opts.Alt) == "images/edits" {
		return cliproxyexecutor.Response{}, statusErr{code: http.StatusBadRequest, msg: "MiniMax image editing is not supported"}
	}
	if minimaxIsMediaAlt(opts.Alt) {
		return e.executeImageGeneration(ctx, auth, req, opts)
	}
	if e.multi != nil {
		return e.multi.Execute(ctx, auth, req, opts)
	}
	return e.OpenAICompatExecutor.Execute(ctx, auth, req, opts)
}

// ExecuteStream mirrors Execute for the streaming entry point.
func (e *MiniMaxExecutor) ExecuteStream(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	if strings.TrimSpace(opts.Alt) == "images/edits" {
		return nil, statusErr{code: http.StatusBadRequest, msg: "MiniMax image editing is not supported"}
	}
	if minimaxIsMediaAlt(opts.Alt) {
		return e.executeImageGenerationStream(ctx, auth, req, opts)
	}
	if e.multi != nil {
		return e.multi.ExecuteStream(ctx, auth, req, opts)
	}
	return e.OpenAICompatExecutor.ExecuteStream(ctx, auth, req, opts)
}

// CountTokens delegates to the multi-protocol router according to the active wire protocol.
func (e *MiniMaxExecutor) CountTokens(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	if e.multi != nil {
		return e.multi.CountTokens(ctx, auth, req, opts)
	}
	return e.OpenAICompatExecutor.CountTokens(ctx, auth, req, opts)
}
