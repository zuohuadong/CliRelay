package executor

import "github.com/router-for-me/CLIProxyAPI/v6/internal/codexclientver"

// currentCodexClient is the version the request path presents when the model
// asks for nothing newer. Expectations are built from it so bumping the client
// floor does not mean editing every Codex test.
func currentCodexClient() string { return codexclientver.Required("") }
