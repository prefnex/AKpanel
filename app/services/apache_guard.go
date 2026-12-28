package services

import (
	"os"
	"strings"

	"goravel/app/paths"
	"goravel/app/templates"
)

// What a .htaccess in a home may do. "AllowOverride All" let one account follow links into
// another account's files (Options), hand requests to another account's PHP socket
// (SetHandler) and load Lua code into Apache itself (LuaHook*, part of every override
// class). So the directives are listed one by one, and apache/site-guard.lua checks what
// RewriteRule can still reach.

const apacheGuardPath = "/etc/apache2/akpanel/site-guard.lua"

// maxOverrideList is how many names Apache reads from one AllowOverrideList (AP_MAX_ARGC);
// it drops the rest without a word, and a second line replaces the first.
const maxOverrideList = 64

var htaccessCore = strings.Fields(`<Files <FilesMatch <If <ElseIf <Else <IfModule <IfDefine <IfVersion
<Limit <LimitExcept <RequireAll <RequireAny <RequireNone
AcceptPathInfo AddCharset AddDefaultCharset AddEncoding AddLanguage AddOutputFilter AddOutputFilterByType AddType
Allow AuthBasicProvider AuthName AuthType AuthUserFile BrowserMatch BrowserMatchNoCase CGIPassAuth Deny
DirectoryIndex DirectorySlash ErrorDocument FallbackResource FileETag ForceType Header LimitRequestBody Order
Redirect RedirectMatch RedirectPermanent RedirectTemp RemoveType RequestHeader Require
RewriteBase RewriteCond RewriteEngine RewriteOptions RewriteRule Satisfy
SetEnv SetEnvIf SetEnvIfNoCase SetOutputFilter UnsetEnv`)

// Directives of modules a server may not have enabled: Apache warns about names it does
// not know on every reload.
var htaccessByModule = []struct{ module, directives string }{
	{"expires", "ExpiresActive ExpiresByType ExpiresDefault"},
	{"authz_groupfile", "AuthGroupFile"},
	{"ssl", "SSLRequireSSL"},
}

func htaccessDirectives() string {
	list := append([]string{}, htaccessCore...)
	for _, m := range htaccessByModule {
		if _, err := os.Stat("/etc/apache2/mods-enabled/" + m.module + ".load"); err == nil {
			list = append(list, strings.Fields(m.directives)...)
		}
	}
	return `"` + strings.Join(list, `" "`) + `"`
}

// writeApacheGuard writes the script account vhosts load. It must exist before they do:
// Apache answers 500 when a hook script is missing.
func writeApacheGuard(t *fsTxn) error {
	script, err := templates.Render("apache", "site-guard.lua.tmpl", map[string]string{"UserHomes": paths.UserHomes})
	if err != nil {
		return err
	}
	return t.Write(apacheGuardPath, script, 0644)
}
