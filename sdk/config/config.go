// Package config provides the public SDK configuration API.
//
// It re-exports the server configuration types and helpers so external projects can
// embed CLIProxyAPI without importing internal packages.
package config

import bridgeconfig "github.com/router-for-me/CLIProxyAPI/v6/sdkbridge/config"

type SDKConfig = bridgeconfig.SDKConfig

type Config = bridgeconfig.Config
type APIKeyEntry = bridgeconfig.APIKeyEntry

type StreamingConfig = bridgeconfig.StreamingConfig

type CodexExecutorOptions = bridgeconfig.CodexExecutorOptions
type CodexLiveMediaRelayConfig = bridgeconfig.CodexLiveMediaRelayConfig
type CodexLiveICEServerConfig = bridgeconfig.CodexLiveICEServerConfig
type ResponsesWebsocketConfig = bridgeconfig.ResponsesWebsocketConfig
type RoutingConfig = bridgeconfig.RoutingConfig
type RoutingChannelGroup = bridgeconfig.RoutingChannelGroup
type RoutingPathRoute = bridgeconfig.RoutingPathRoute
type ChannelGroupMatch = bridgeconfig.ChannelGroupMatch
type GroupScheduling = bridgeconfig.GroupScheduling
type GroupStickyConfig = bridgeconfig.GroupStickyConfig
type TLSConfig = bridgeconfig.TLSConfig
type PprofConfig = bridgeconfig.PprofConfig
type RemoteManagement = bridgeconfig.RemoteManagement
type AmpCode = bridgeconfig.AmpCode
type OAuthModelAlias = bridgeconfig.OAuthModelAlias
type PayloadConfig = bridgeconfig.PayloadConfig
type PayloadRule = bridgeconfig.PayloadRule
type PayloadFilterRule = bridgeconfig.PayloadFilterRule
type PayloadReplaceRule = bridgeconfig.PayloadReplaceRule
type PayloadReplaceTarget = bridgeconfig.PayloadReplaceTarget
type PayloadReplacement = bridgeconfig.PayloadReplacement
type PayloadModelRule = bridgeconfig.PayloadModelRule

type GeminiKey = bridgeconfig.GeminiKey
type CodexKey = bridgeconfig.CodexKey
type XAIKey = bridgeconfig.XAIKey
type ClaudeKey = bridgeconfig.ClaudeKey
type BedrockKey = bridgeconfig.BedrockKey
type BedrockModel = bridgeconfig.BedrockModel
type OpenCodeGoKey = bridgeconfig.OpenCodeGoKey
type OpenCodeGoModel = bridgeconfig.OpenCodeGoModel
type ClineKey = bridgeconfig.ClineKey
type ClineModel = bridgeconfig.ClineModel
type OllamaCloudKey = bridgeconfig.OllamaCloudKey
type OllamaCloudModel = bridgeconfig.OllamaCloudModel
type CommandCodeKey = bridgeconfig.CommandCodeKey
type CommandCodeModel = bridgeconfig.CommandCodeModel
type MetaKey = bridgeconfig.MetaKey
type MetaModel = bridgeconfig.MetaModel
type Sub2APIModel = bridgeconfig.Sub2APIModel
type ZhipuKey = bridgeconfig.ZhipuKey
type DeepSeekKey = bridgeconfig.DeepSeekKey
type MiniMaxKey = bridgeconfig.MiniMaxKey
type TypeSafeKey = bridgeconfig.TypeSafeKey
type VertexCompatKey = bridgeconfig.VertexCompatKey
type VertexCompatModel = bridgeconfig.VertexCompatModel
type OpenAICompatibility = bridgeconfig.OpenAICompatibility
type OpenAICompatibilityAPIKey = bridgeconfig.OpenAICompatibilityAPIKey
type OpenAICompatibilityModel = bridgeconfig.OpenAICompatibilityModel

type TLS = bridgeconfig.TLSConfig

const (
	DefaultPanelGitHubRepository = bridgeconfig.DefaultPanelGitHubRepository
	DefaultBedrockRegion         = bridgeconfig.DefaultBedrockRegion
	DefaultClineBaseURL          = bridgeconfig.DefaultClineBaseURL
	DefaultOllamaCloudBaseURL    = bridgeconfig.DefaultOllamaCloudBaseURL
	DefaultCommandCodeBaseURL    = bridgeconfig.DefaultCommandCodeBaseURL
	DefaultMetaBaseURL           = bridgeconfig.DefaultMetaBaseURL
	DefaultXAIBaseURL            = bridgeconfig.DefaultXAIBaseURL
	DefaultZhipuBaseURL          = bridgeconfig.DefaultZhipuBaseURL
	DefaultDeepSeekBaseURL       = bridgeconfig.DefaultDeepSeekBaseURL
	DefaultMiniMaxBaseURL        = bridgeconfig.DefaultMiniMaxBaseURL
	DefaultTypeSafeBaseURL       = bridgeconfig.DefaultTypeSafeBaseURL
	DefaultPprofAddr             = bridgeconfig.DefaultPprofAddr

	DistributionWeighted     = bridgeconfig.DistributionWeighted
	DistributionLeastLoad    = bridgeconfig.DistributionLeastLoad
	DistributionFillFirst    = bridgeconfig.DistributionFillFirst
	DistributionResetAware   = bridgeconfig.DistributionResetAware
	DefaultStickyMaxRequests = bridgeconfig.DefaultStickyMaxRequests
	StickyRebindOnAny        = bridgeconfig.StickyRebindOnAny
	StickyRebindOnQuota      = bridgeconfig.StickyRebindOnQuota
	StickyRebindOnNever      = bridgeconfig.StickyRebindOnNever
)

func NormalizeDistribution(value string) string {
	return bridgeconfig.NormalizeDistribution(value)
}

func NormalizeStickyRebindOn(value string) string {
	return bridgeconfig.NormalizeStickyRebindOn(value)
}

func MigrateLegacyPriorities(priorities map[string]int) map[string]int {
	return bridgeconfig.MigrateLegacyPriorities(priorities)
}

func LoadConfig(configFile string) (*Config, error) { return bridgeconfig.LoadConfig(configFile) }

func LoadConfigOptional(configFile string, optional bool) (*Config, error) {
	return bridgeconfig.LoadConfigOptional(configFile, optional)
}

func SaveConfigPreserveComments(configFile string, cfg *Config) error {
	return bridgeconfig.SaveConfigPreserveComments(configFile, cfg)
}

func SaveConfigPreserveCommentsUpdateNestedScalar(configFile string, path []string, value string) error {
	return bridgeconfig.SaveConfigPreserveCommentsUpdateNestedScalar(configFile, path, value)
}

func NormalizeCommentIndentation(data []byte) []byte {
	return bridgeconfig.NormalizeCommentIndentation(data)
}

func NormalizeRoutingStrategy(strategy string) string {
	return bridgeconfig.NormalizeRoutingStrategy(strategy)
}
