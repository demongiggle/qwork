// Package launchers provides the portable scripts for installations upgraded
// by an older, executable-only updater.
package launchers

import _ "embed"

//go:embed run.sh
var Shell string

//go:embed run.bat
var Batch string
