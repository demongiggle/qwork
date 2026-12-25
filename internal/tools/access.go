package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/DemonGiggle/qwork/internal/llm"
	"github.com/DemonGiggle/qwork/internal/vault"
)

var errAccess = errors.New("permission request rejected: use the declared fields, supported resources and no credentials")

type accessSpec struct {
	name, description string
	fields            []string
}

// Keep the model schema, strict preflight and broker dispatch in agreement.
// No optional fields, arbitrary command strings, headers or environment.
var accessSpecs = []accessSpec{
	{"import_document", "Copy one document from the user's specified home folder into this workspace under the same name.", []string{"folder", "file"}},
	{"export_document", "Copy one document from this workspace to the user's specified home folder under the same name.", []string{"folder", "file", "overwrite"}},
	{"list_documents", "List supported document names directly in one home folder. Does not read file contents.", []string{"folder"}},
	{"copy_session_document", "Copy a named top-level document from another main chat into this workspace.", []string{"session", "file"}},
	{"download_file", "GET a public HTTPS URL once into a new workspace file. For internal GETs the operator must also enable the exact URL. No redirects.", []string{"url", "file"}},
	{"upload_file", "POST a workspace document as raw bytes to one public HTTPS URL. No redirects.", []string{"url", "file"}},
	{"git_clone", "Shallow clone one public HTTPS Git repository (default branch, latest commit) into a new directory in this workspace. No credentials, redirects or submodules.", []string{"url", "destination"}},
	{"install_wheel", "Install one exact pure Python package version from PyPI in this session's TMPDIR/packages, without dependencies. Use sys.path.insert(0, os.path.join(os.environ['TMPDIR'],'packages')) in Python.", []string{"package", "version"}},
}

func isAccessTool(name string) bool {
	for _, s := range accessSpecs {
		if s.name == name {
			return true
		}
	}
	return false
}
func accessSchemas() []llm.Tool {
	fields := map[string]any{
		"folder":      map[string]any{"type": "string", "enum": []string{"Desktop", "Downloads", "Documents"}},
		"file":        strParam("One ordinary document filename without directories, such as report.pdf, data.csv or sales.xlsx."),
		"overwrite":   map[string]any{"type": "boolean", "description": "True only to replace an existing document."},
		"url":         strParam("Exact URL without credentials, fragments or signed query parameters."),
		"session":     strParam("Source chat ID provided by the user."),
		"package":     strParam("PyPI project name, for example openpyxl."),
		"destination": strParam("New top-level directory name, for example project. Do not include workspace/ or a path separator."),
		"version":     strParam("Exact release, for example 3.1.5."),
	}
	var out []llm.Tool
	for _, spec := range accessSpecs {
		props := map[string]any{}
		for _, key := range spec.fields {
			props[key] = fields[key]
		}
		out = append(out, llm.Tool{Name: spec.name, Description: "Requires one-time approval. " + spec.description, Parameters: map[string]any{"type": "object", "properties": props, "required": spec.fields, "additionalProperties": false}})
	}
	return out
}

var (
	packageName    = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9._-]{0,99}$")
	packageVersion = regexp.MustCompile("^[0-9]+([.][0-9]+){1,3}$")
	privateName    = regexp.MustCompile("(?i)(cookie|credential|passw(or)?d|secret|token|private.?key|api.?key|id_rsa|id_ed25519|netrc|oauth)")
)

func documentName(name string) bool {
	if !vault.Valid(name) || !filepath.IsLocal(name) || strings.ContainsAny(name, "/~") || strings.HasPrefix(name, ".") || strings.TrimSpace(name) != name || privateName.MatchString(name) || strings.IndexFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return false
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".pdf", ".docx", ".xlsx", ".pptx", ".csv", ".tsv", ".txt", ".md", ".json", ".png", ".jpg", ".jpeg", ".webp":
		return true
	}
	return false
}

// CheckAccessRequest is a side-effect-free preflight. No directory probes,
// DNS, downloads or host file reads are permitted before review.
func (r *Registry) CheckAccessRequest(tc llm.ToolCall) error {
	for _, spec := range accessSpecs {
		if spec.name != tc.Name {
			continue
		}
		if r.sessionID == "" || !r.ToolEnabled(tc.Name) {
			return errAccess
		}
		args, err := parseAccess(tc.Arguments, spec.fields)
		if err != nil {
			return err
		}
		if tc.Name == "git_clone" {
			return validateClone(args["url"], args["destination"])
		}
		if tc.Name == "upload_file" || tc.Name == "download_file" {
			return validateTransferURL(args["url"], tc.Name == "download_file")
		}
		return nil
	}
	return nil
}

// Use a token stream so duplicate/case-aliased fields cannot make a client
// display one resource and the server use another.
func parseAccess(raw json.RawMessage, fields []string) (map[string]string, error) {
	d := json.NewDecoder(strings.NewReader(string(raw)))
	if tok, e := d.Token(); e != nil || tok != json.Delim('{') || !json.Valid(raw) {
		return nil, errAccess
	}
	args := map[string]string{}
	for d.More() {
		k, e := d.Token()
		key, ok := k.(string)
		if _, dup := args[key]; e != nil || !ok || dup {
			return nil, errAccess
		}
		v, e := d.Token()
		if e != nil {
			return nil, errAccess
		}
		if key == "overwrite" {
			b, ok := v.(bool)
			if !ok {
				return nil, errAccess
			}
			args[key] = fmt.Sprint(b)
			continue
		}
		s, ok := v.(string)
		if !ok || s == "" {
			return nil, errAccess
		}
		args[key] = s
		switch key {
		case "folder":
			if s != "Desktop" && s != "Documents" && s != "Downloads" {
				return nil, errAccess
			}
		case "file":
			if !documentName(s) {
				return nil, errAccess
			}
		case "session":
			if validateSessionDir(s) != nil {
				return nil, errAccess
			}
		case "package":
			if !packageName.MatchString(s) || strings.Contains(s, "..") {
				return nil, errAccess
			}
		case "version":
			if len(s) > 40 || !packageVersion.MatchString(s) {
				return nil, errAccess
			}
		case "url", "destination":
		default:
			return nil, errAccess
		}
	}
	if len(args) != len(fields) {
		return nil, errAccess
	}
	for _, key := range fields {
		if args[key] == "" {
			return nil, errAccess
		}
	}
	return args, nil
}

func (r *Registry) runAccess(ctx context.Context, tc llm.ToolCall) (string, error) {
	for _, spec := range accessSpecs {
		if spec.name != tc.Name {
			continue
		}
		a, err := parseAccess(tc.Arguments, spec.fields)
		if err != nil {
			return "", err
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		switch tc.Name {
		case "git_clone":
			return r.gitClone(ctx, a["url"], a["destination"])
		case "install_wheel":
			return r.installWheel(ctx, a["package"], a["version"])
		case "download_file", "upload_file":
			return r.transferHTTP(ctx, tc.Name, a["url"], a["file"])
		default:
			return r.transferDocument(ctx, tc.Name, a)
		}
	}
	return "", errAccess
}
