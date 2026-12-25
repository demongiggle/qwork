// Package approval binds human decisions to one operation in one turn.
// Grants are in-process only. No provider or HTTP JSON field can supply one.
package approval

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/DemonGiggle/qwork/internal/llm"
)

const Timeout = 90 * time.Second

type grantKey struct{}
type grant struct {
	owner          any // the session's registry pointer, unique even across follow-ups
	id, name, args string
	deadline       time.Time
	used           atomic.Bool
}

// WithGrant is called by the agent only after a successful review. The
// deadline limits when the action can begin, not how long it can run.
func WithGrant(ctx context.Context, owner any, call llm.ToolCall, deadline time.Time) context.Context {
	return context.WithValue(ctx, grantKey{}, &grant{owner: owner, id: call.ID, name: call.Name, args: string(call.Arguments), deadline: deadline})
}

func Consume(ctx context.Context, owner any, call llm.ToolCall) bool {
	g, _ := ctx.Value(grantKey{}).(*grant)
	return g != nil && !g.used.Swap(true) && ctx.Err() == nil && time.Now().Before(g.deadline) &&
		g.owner == owner && g.id == call.ID && g.name == call.Name && g.args == string(call.Arguments)
}

// Access describes authority in application-controlled language. Exact
// resources come from the validated arguments displayed alongside it.
func Access(name string) string {
	switch name {
	case "import_document":
		return "Read one external document and copy it into this chat. Its contents can be sent to the model."
	case "export_document":
		return "Copy one workspace document to your computer. Replace an existing file only when overwrite is true."
	case "list_documents":
		return "Share document names in one folder with the model. No file contents or subfolders."
	case "copy_session_document":
		return "Read one document from another chat and copy it into this chat."
	case "download_file":
		return "Send one GET request and save the response as a new workspace file. No redirects."
	case "upload_file":
		return "Send the entire workspace file to this HTTPS address in one POST. No redirects."
	case "git_clone":
		return "Download the default branch of this public HTTPS repository into a new workspace folder. Includes Git metadata and the latest commit. No sign-in or submodules."
	case "install_wheel":
		return "Download this version from PyPI and install one pure Python wheel in session scratch. The package can run code in the sandbox."
	case "delete_tool":
		return "Delete a shared script for future turns across all chats."
	case "generate_image":
		return "Send the prompt and listed references to the image provider. Charges may apply."
	default:
		return "Run the named tool with these exact arguments."
	}
}
