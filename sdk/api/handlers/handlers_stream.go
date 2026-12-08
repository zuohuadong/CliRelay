package handlers

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/routing/modelcapacity"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/loopdetect"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
)

// ExecuteStreamWithAuthManager executes a streaming request via the core auth manager.
// This path is the only supported execution route.
// The returned http.Header carries upstream response headers captured before streaming begins.
func (h *BaseAPIHandler) ExecuteStreamWithAuthManager(ctx context.Context, handlerType, modelName string, rawJSON []byte, alt string) (<-chan []byte, http.Header, <-chan *StreamErrorMessage) {
	dataChan, upstreamHeaders, errChan, startErr := h.StartStreamWithAuthManager(ctx, handlerType, modelName, rawJSON, alt)
	if startErr == nil {
		return dataChan, upstreamHeaders, errChan
	}
	legacyErrChan := make(chan *StreamErrorMessage, 1)
	legacyErrChan <- startErr
	close(legacyErrChan)
	return nil, nil, legacyErrChan
}

// StartStreamWithAuthManager starts a streaming request via the core auth manager.
// Errors returned directly from this method happen before any downstream stream
// bytes are written, so HTTP handlers can still return a normal JSON error.
func (h *BaseAPIHandler) StartStreamWithAuthManager(ctx context.Context, handlerType, modelName string, rawJSON []byte, alt string) (<-chan []byte, http.Header, <-chan *StreamErrorMessage, *StreamErrorMessage) {
	// A conversation stuck in a tool-call loop is answered here, not sent
	// upstream: for a virtual model once, whichever member would have run it.
	if reply, ok := toolLoopReply(ctx, handlerType, modelName, rawJSON, alt, true); ok {
		data, errs := localStream(reply.Stream())
		return data, loopGuardHeaders(loopdetect.KindToolLoop), errs, nil
	}
	// The guard's mark rides on ctx into the executor, whose usage reporter reads
	// it when a cut reply's upstream request is canceled. Nothing is counted
	// before the first byte, so a virtual model's members share one guard.
	ctx, guard := newReplyGuard(ctx, modelName)
	ctx, waits := h.startStreamWaits(ctx, alt)
	defer waits.handOver()
	if plan := virtualModelPlanFor(ctx, modelName); plan != nil {
		return h.startVirtualModelStream(ctx, waits, guard, plan, handlerType, rawJSON, alt)
	}
	stream, errMsg := h.beginStream(ctx, handlerType, modelName, rawJSON, alt)
	if committed := waits.handOver(); errMsg != nil {
		if committed {
			return failedAfterCommit(errMsg)
		}
		return nil, nil, nil, errMsg
	}
	dataChan, upstreamHeaders, errChan := h.forwardStream(handlerType, stream, guard, nil)
	return dataChan, upstreamHeaders, errChan, nil
}

// startedStream is a stream the scheduler handed over: the context it runs
// under, and what a bootstrap retry needs to start it again.
type startedStream struct {
	ctx    context.Context
	result *coreexecutor.StreamResult
	retry  *streamRetryState
}

// beginStream asks the scheduler for a stream of modelName. ctx carries the
// waits of startStreamWaits; once they are handed over (a virtual model's next
// member, started from the forwarding goroutine) the scheduler waits silently.
func (h *BaseAPIHandler) beginStream(ctx context.Context, handlerType, modelName string, rawJSON []byte, alt string) (*startedStream, *StreamErrorMessage) {
	providers, normalizedModel, errMsg := h.getRequestDetails(ctx, modelName)
	if errMsg != nil {
		return nil, errMsg
	}
	reqMeta := executionMetadata(ctx)
	reqMeta[coreexecutor.RequestedModelMetadataKey] = normalizedModel
	payload := rawJSON
	if len(payload) == 0 {
		payload = nil
	}
	req := coreexecutor.Request{
		Model:   normalizedModel,
		Payload: payload,
	}
	opts := coreexecutor.Options{
		Stream:          true,
		Alt:             alt,
		OriginalRequest: rawJSON,
		SourceFormat:    sdktranslator.FromString(handlerType),
	}
	opts.Metadata = reqMeta
	streamResult, err := h.AuthManager.ExecuteStream(ctx, providers, req, opts)
	if err != nil {
		return nil, executionError(err)
	}
	return &startedStream{
		ctx:    ctx,
		result: streamResult,
		retry:  &streamRetryState{providers: providers, req: req, opts: opts},
	}, nil
}

// forwardStream hands a started stream to a goroutine that forwards it to the
// protocol handler, retrying on another account while nothing has reached the
// client. guard ends a reply that has become a loop; next, when set, moves a
// virtual model on to its next member once those retries are used up.
func (h *BaseAPIHandler) forwardStream(handlerType string, stream *startedStream, guard *replyGuard, next streamNextMember) (<-chan []byte, http.Header, <-chan *StreamErrorMessage) {
	passthroughHeadersEnabled := PassthroughHeadersEnabled(h.Cfg)
	// Capture upstream headers from the initial connection synchronously before the goroutine starts.
	// Keep a mutable map so bootstrap retries can replace it before first payload is sent.
	var upstreamHeaders http.Header
	if passthroughHeadersEnabled {
		upstreamHeaders = cloneHeader(FilterUpstreamHeaders(stream.result.Headers))
		if upstreamHeaders == nil {
			upstreamHeaders = make(http.Header)
		}
	}
	chunks := stream.result.Chunks
	dataChan := make(chan []byte)
	errChan := make(chan *StreamErrorMessage, 1)
	maxBootstrapRetries := StreamingBootstrapRetries(h.Cfg)
	if maxBootstrapRetries <= 0 && next == nil {
		// The no-retry path does not close over the request (see streamRetryState).
		go forwardStreamWithoutBootstrapRetry(stream.ctx, handlerType, chunks, dataChan, errChan, guard)
	} else {
		go forwardStreamWithBootstrapRetry(
			stream.ctx,
			handlerType,
			stream.retry,
			passthroughHeadersEnabled,
			upstreamHeaders,
			chunks,
			dataChan,
			errChan,
			max(maxBootstrapRetries, 0),
			newStreamFailover(h, stream.result),
			guard,
			next,
		)
	}
	return dataChan, upstreamHeaders, errChan
}

// streamNextMember starts the next member of a virtual model after cause ended
// the current one before its first byte. It returns the member's stream, or
// the error to report when no member is left to take over.
type streamNextMember func(cause error) (*startedStream, *StreamErrorMessage)

// streamRetryState is what a bootstrap retry needs to start the request again.
// req and opts carry the inbound body (several MB for a large prompt) twice
// over, so the forwarding goroutine reaches them only through this pointer and
// lets go of it with the first payload, after which no retry is possible:
// a stream that runs for minutes must not keep its request alive all along.
type streamRetryState struct {
	providers []string
	req       coreexecutor.Request
	opts      coreexecutor.Options
}

func forwardStreamWithoutBootstrapRetry(
	ctx context.Context,
	handlerType string,
	chunks <-chan coreexecutor.StreamChunk,
	dataChan chan<- []byte,
	errChan chan<- *StreamErrorMessage,
	guard *replyGuard,
) {
	defer close(dataChan)
	defer close(errChan)
	for {
		chunk, ok := recvStreamChunk(ctx, chunks)
		if !ok {
			return
		}
		if chunk.Err != nil {
			_ = sendStreamErr(ctx, errChan, streamErrorMessageFromErr(chunk.Err))
			return
		}
		if len(chunk.Payload) == 0 {
			continue
		}
		if handlerType == "openai-response" {
			if err := validateSSEDataJSON(chunk.Payload); err != nil {
				_ = sendStreamErr(ctx, errChan, &StreamErrorMessage{StatusCode: http.StatusBadGateway, Error: err})
				return
			}
		}
		if cut := guard.inspect(chunk.Payload); cut != nil {
			_ = sendStreamErr(ctx, errChan, cut)
			return
		}
		if !sendStreamData(ctx, dataChan, cloneBytes(chunk.Payload)) {
			return
		}
	}
}

func forwardStreamWithBootstrapRetry(
	ctx context.Context,
	handlerType string,
	retry *streamRetryState,
	passthroughHeadersEnabled bool,
	upstreamHeaders http.Header,
	chunks <-chan coreexecutor.StreamChunk,
	dataChan chan<- []byte,
	errChan chan<- *StreamErrorMessage,
	maxBootstrapRetries int,
	failover *streamFailover,
	guard *replyGuard,
	next streamNextMember,
) {
	defer close(dataChan)
	defer close(errChan)
	sentPayload := false
	bootstrapRetries := 0
	sameAccountRetries := 0
	maxSameAccountRetries := 0
	if failover != nil && failover.h != nil && failover.h.Cfg != nil {
		maxSameAccountRetries = failover.h.Cfg.CodexCapacitySameAccountRetries()
	}
	// Upstream holds preamble and terminal-error frames back until it knows the
	// turn will not be retried, so a failed bootstrap does not leak them.
	preamble := newResponsesBootstrapBuffer(handlerType)

outer:
	for {
		for {
			chunk, ok := recvStreamChunk(ctx, chunks)
			if !ok {
				if !sentPayload {
					_ = preamble.flushAll(ctx, dataChan)
				}
				return
			}
			if chunk.Err != nil {
				streamErr := chunk.Err
				capacityErr := modelCapacityStreamErr(streamErr)
				if capacityErr && retry != nil {
					// The refusal is model-scoped: remember it so the next turn
					// that could run another member starts with that one.
					modelcapacity.Mark(retry.req.Model, time.Now())
				}
				// Safe bootstrap recovery: if the upstream fails before any substantive payload
				// bytes are sent, retry on another account (the failover excludes every account
				// that already failed this request, so the candidate count bounds the retries too).
				if !sentPayload && bootstrapRetries < maxBootstrapRetries && bootstrapEligibleStreamErr(streamErr) {
					bootstrapRetries++
					retryResult, retryErr := failover.retry(ctx, retry.providers, retry.req, retry.opts, streamErr, bootstrapRetries, maxBootstrapRetries)
					if retryErr == nil {
						preamble.reset()
						if passthroughHeadersEnabled {
							replaceHeader(upstreamHeaders, FilterUpstreamHeaders(retryResult.Headers))
						}
						chunks = retryResult.Chunks
						continue outer
					}
					streamErr = retryErr
				}
				// A virtual model turns to its next member while nothing has
				// reached the client; that member gets its own retries. A member
				// is a different model, which is what a capacity rejection asks
				// for, so it goes before asking this model again.
				var memberLeftMsg *StreamErrorMessage
				if !sentPayload && next != nil {
					member, msg := next(streamErr)
					if member != nil {
						preamble.reset()
						if passthroughHeadersEnabled {
							replaceHeader(upstreamHeaders, FilterUpstreamHeaders(member.result.Headers))
						}
						ctx, retry, chunks = member.ctx, member.retry, member.result.Chunks
						failover = newStreamFailover(failover.h, member.result)
						bootstrapRetries = 0
						continue outer
					}
					memberLeftMsg = msg
				}
				// No member and no other account could take the turn: a capacity
				// rejection is model-scoped and short-lived, so asking the same
				// account again after a pause is what the client would have done
				// by hand.
				if capacityErr && !sentPayload && failover != nil && failover.h != nil &&
					sameAccountRetries < maxSameAccountRetries {
					sameAccountRetries++
					if !waitStreamRetry(ctx, codexCapacityRetryDelay) {
						return
					}
					if retryResult, sameErr := failover.h.AuthManager.ExecuteStream(ctx, retry.providers, retry.req, retry.opts); sameErr == nil {
						failover.adopt(retryResult)
						if passthroughHeadersEnabled {
							replaceHeader(upstreamHeaders, FilterUpstreamHeaders(retryResult.Headers))
						}
						chunks = retryResult.Chunks
						continue outer
					} else {
						streamErr = sameErr
					}
				}
				if !sentPayload && shouldPreserveTerminalFramesOnFinalError(ctx, streamErr) {
					_ = preamble.flushAll(ctx, dataChan)
				}
				if memberLeftMsg != nil {
					_ = sendStreamErr(ctx, errChan, memberLeftMsg)
					return
				}
				_ = sendStreamErr(ctx, errChan, streamErrorMessageFromErr(streamErr))
				return
			}
			if len(chunk.Payload) == 0 {
				continue
			}
			if handlerType == "openai-response" {
				if err := validateSSEDataJSON(chunk.Payload); err != nil {
					if !sentPayload {
						_ = preamble.flushAll(ctx, dataChan)
					}
					_ = sendStreamErr(ctx, errChan, &StreamErrorMessage{StatusCode: http.StatusBadGateway, Error: err})
					return
				}
			}
			if cut := guard.inspect(chunk.Payload); cut != nil {
				if !sentPayload {
					_ = preamble.flushAll(ctx, dataChan)
				}
				_ = sendStreamErr(ctx, errChan, cut)
				return
			}
			if !sentPayload && preamble.enabled {
				switch preamble.classify(chunk.Payload) {
				case responsesChunkPreamble:
					if len(preamble.preambles) < maxResponsesBootstrapPreambleChunks {
						preamble.preambles = append(preamble.preambles, cloneBytes(chunk.Payload))
						continue
					}
				case responsesChunkTerminalError:
					preamble.pendingTerminal = append(preamble.pendingTerminal, cloneBytes(chunk.Payload))
					continue
				}
				if !preamble.flushPreambles(ctx, dataChan) {
					return
				}
			}
			sentPayload = true
			// The model served: whatever a capacity refusal recorded about it is
			// over, so the next turn must not start with another member for it.
			if retry != nil {
				modelcapacity.Forget(retry.req.Model)
			}
			// Past the first substantive byte there is no retry, so nothing needs the
			// request any more (see streamRetryState).
			retry, next = nil, nil
			if !sendStreamData(ctx, dataChan, cloneBytes(chunk.Payload)) {
				return
			}
		}
	}
}

func recvStreamChunk(ctx context.Context, chunks <-chan coreexecutor.StreamChunk) (coreexecutor.StreamChunk, bool) {
	if ctx == nil {
		chunk, ok := <-chunks
		return chunk, ok
	}
	select {
	case <-ctx.Done():
		return coreexecutor.StreamChunk{}, false
	case chunk, ok := <-chunks:
		return chunk, ok
	}
}

func sendStreamErr(ctx context.Context, errChan chan<- *StreamErrorMessage, msg *StreamErrorMessage) bool {
	if ctx == nil {
		errChan <- msg
		return true
	}
	select {
	case <-ctx.Done():
		return false
	case errChan <- msg:
		return true
	}
}

func sendStreamData(ctx context.Context, dataChan chan<- []byte, chunk []byte) bool {
	if ctx == nil {
		dataChan <- chunk
		return true
	}
	select {
	case <-ctx.Done():
		return false
	case dataChan <- chunk:
		return true
	}
}

func bootstrapEligibleStreamErr(err error) bool {
	status := statusFromError(err)
	if status == 0 {
		return true
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusPaymentRequired,
		http.StatusRequestTimeout, http.StatusTooManyRequests:
		return true
	default:
		return status >= http.StatusInternalServerError
	}
}

func streamErrorMessageFromErr(streamErr error) *StreamErrorMessage {
	if msg := egressUnavailableMessage(streamErr); msg != nil {
		return msg
	}
	if msg := providerAccessFrozenMessage(streamErr); msg != nil {
		return msg
	}
	if msg := sessionSafetyBlockedMessage(streamErr); msg != nil {
		return msg
	}
	status := statusForUnclassifiedError(streamErr)
	if se, ok := streamErr.(interface{ StatusCode() int }); ok && se != nil {
		if code := se.StatusCode(); code > 0 {
			status = code
		}
	}
	var addon http.Header
	if he, ok := streamErr.(interface{ Headers() http.Header }); ok && he != nil {
		if hdr := he.Headers(); hdr != nil {
			addon = hdr.Clone()
		}
	}
	return &StreamErrorMessage{StatusCode: status, Error: streamErr, Addon: addon}
}

// codexCapacityRetryDelay is how long a capacity retry waits before asking the
// same account again. Capacity windows are short, so a long pause would only
// make a late turn later.
const codexCapacityRetryDelay = time.Second

// modelCapacityStreamErr reports whether err is the "selected model is at
// capacity" rejection. It is a 429 whose message names the capacity window; the
// status alone would also match ordinary rate limits, which must keep their
// existing handling.
func modelCapacityStreamErr(err error) bool {
	if err == nil {
		return false
	}
	status := statusFromError(err)
	if status != http.StatusTooManyRequests && status != http.StatusBadGateway && status != http.StatusServiceUnavailable {
		return false
	}
	message := strings.ToLower(err.Error())
	// "at capacity" is the model-scoped refusal; the overload wording is the
	// fleet-wide one and behaves identically for the caller: nothing reached the
	// client, and the same account usually answers the next second.
	if strings.Contains(message, "at capacity") || strings.Contains(message, "model_at_capacity") {
		return true
	}
	return strings.Contains(message, "server_is_overloaded") ||
		strings.Contains(message, "service_unavailable_error") ||
		strings.Contains(message, "servers are currently overloaded") ||
		strings.Contains(message, "overloaded")
}

// waitStreamRetry waits for d unless the client goes away first.
func waitStreamRetry(ctx context.Context, d time.Duration) bool {
	if ctx == nil {
		time.Sleep(d)
		return true
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
