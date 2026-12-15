package api

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/runtime/executor"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers/openai"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// handleTypeSafeSystemOne serves POST /v1/systemone and POST /:group/v1/systemone
// through the standard inference pipeline (API-key authentication, tenant isolation,
// group routing, model gate, quotas, account failover, and token billing).
func (s *Server) handleTypeSafeSystemOne(c *gin.Context) {
	if s == nil || s.handlers == nil {
		c.JSON(http.StatusServiceUnavailable, handlers.ErrorResponse{
			Error: handlers.ErrorDetail{Message: "server handlers unavailable", Type: "server_error"},
		})
		return
	}
	body, ok := handlers.ReadJSONRequestBody(c)
	if !ok {
		return
	}

	rawModel := gjson.GetBytes(body, "model")
	if rawModel.Exists() && rawModel.Type != gjson.String && rawModel.Type != gjson.Null {
		c.JSON(http.StatusBadRequest, handlers.ErrorResponse{
			Error: handlers.ErrorDetail{Message: "field \"model\" must be a string when provided", Type: "invalid_request_error"},
		})
		return
	}
	modelName := strings.TrimSpace(rawModel.String())
	wasOmitted := modelName == ""
	if wasOmitted {
		modelName = registry.DefaultTypeSafeModelID
		if updated, err := sjson.SetBytes(body, "model", modelName); err == nil {
			body = updated
		}
		// modelRestrictionMiddleware skips bodies with no model field; evaluate the
		// resolved default model against the active API-key/group gate explicitly.
		if gate := s.buildModelGate(c); gate != nil {
			if verdict := gate(modelName); verdict != nil {
				c.AbortWithStatusJSON(verdict.StatusCode, modelGateErrorBody(verdict))
				return
			}
		}
	}

	if _, errValidate := executor.ValidateAndNormalizeSystemOnePayload(body, modelName); errValidate != nil {
		c.JSON(http.StatusBadRequest, handlers.ErrorResponse{
			Error: handlers.ErrorDetail{Message: errValidate.Error(), Type: "invalid_request_error"},
		})
		return
	}

	openaiHandler := openai.NewOpenAIAPIHandler(s.handlers)
	c.Header("Content-Type", "application/json")
	ctx, cancel := openaiHandler.GetContextWithCancel(openaiHandler, c, c.Request.Context())
	resp, headers, errMsg := openaiHandler.ExecuteWithAuthManager(ctx, openaiHandler.HandlerType(), modelName, body, executor.TypeSafeSystemOneAlt)
	if errMsg != nil {
		openaiHandler.WriteErrorResponseAs(c, errMsg, handlers.ErrorFormatOpenAI)
		cancel(errMsg.Error)
		return
	}
	handlers.WriteUpstreamHeaders(c.Writer.Header(), headers)
	c.Status(http.StatusOK)
	_, _ = c.Writer.Write(resp)
	cancel()
}
