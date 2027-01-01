// Package urlruletest is the corpus of credential-bearing urls the leak tests
// of the model-server url share, and the split of a url into the pieces a leak
// would show.
package urlruletest

import "strings"

// HostileAtURLs are urls that each hold an ASCII '@', with distinctive user and
// password tokens (USERX, PASSX, s3cr, hunter2, ...) that no fixed text holds.
// A review's "admin:s3cr://et@..." is spelled "etQ" and a "file:" scheme
// "smbq:", because "et" and "file" occur in ordinary plan text ("set up",
// "token file") and would read as a leak that is not one.
func HostileAtURLs() []string {
	return []string{
		"//USERX:PASSX@hq", "///USERX:PASSX@hq", "USERX:p/PASSX@hq", "USERX:p?PASSX@hq",
		"USERX:p#PASSX@hq", "http:/USERX:PASSX@hq", "http:///USERX:PASSX@hq",
		"http//USERX:PASSX@hq", "1http://USERX:PASSX@hq", "http:/\\USERX:PASSX@hq",
		"http:/ /USERX:PASSX@hq",
		"admin:s3cr://etQ@gpu.example:8787", "admin:hunter2://@gpu.example:8787",
		"USERX:PASSX://@hq", " USERX:PASSX://@hq", "USERX2:PASSX2://@hq", "uq:p://q@h1",
		"USERX:PASSX@gpu.example:8787", "https://USERX:PASSX@gpu.example:8787",
		"https://USERX@gpu.example:8787", "USERX@hostq", "USERX:@hostq", "u:p@[::1]:8787",
		"USERX:PASSX@[::1]:8787", "http://USERX:PASSX@[::1]:8787/",
		"@", "@@", "@hostq", "USERX@", "USERX:PASSX@", "@USERX:PASSX",
		"USERX:PASSX@hostq@other9", "USERX@PASSX@hostq", "a1@b2@c3@d4",
		"USERX:PASS\tX@hostq", "USERX:PASSX\n@hostq", "USERX\n:PASSX@hostq\n",
		"USERX:PASSX%40enc@hostq", "USERX%3APASSX@hostq", "http://USERX:PASSX%40w@hostq",
		"http://USERX:p@PASSX/x@gpu.example", "USERX:p@PASSX/x@gpu.example:8787",
		"https://USERX@PASSX?q@hostq", "USERX:PASSX@hostq:8787#fr@other9",
		"http://hostq/path?x=a@b9", "hostq:8787/path?x=USERX@PASSX", "https://hostq:8787/a@b9",
		"\\\\USERX:PASSX@hostq", "http:\\\\USERX:PASSX@hostq", "smbq:///USERX:PASSX@hostq",
		"ftp://USERX:PASSX@hostq", "HTTP://USERX:PASSX@HOSTQ", "javascript://USERX:PASSX@hostq",
		"http://USERX:PASSX@hostq?next=http://vq9:wq9@other9", "http://aq9/bq9://cq9@d19",
		"aq9@bq9://cq9@d19", "USERX:PASSX@@hostq", "USERX:PASSX@:8787", "USERX:PASSX@/zz9",
		"http://[USERX:PASSX@::1]:8787", "admin:s3cr://etQ@gpu.example:8787/v1?k=v#f",
		"USERX:\xff\xfePASSX@hostq", "\xffUSERX@\xfe", "USERX:PASSX@host q",
		"https://USERX:" + strings.Repeat("LONGPASSX", 400) + "@hostq:8787",
		"https://USERX:" + "PASSX@" + strings.Repeat("longhostq.", 300) + "example",
		// The parsed host modelclient quotes is not a 3-byte run of these, so
		// only not pinging them keeps a piece of them off the screen.
		"http://pw/@h", "SeCrEt://u:p@x", "http://%C3%A9%C3%A9/@x",
	}
}

// ClientHostileAtURLs is HostileAtURLs plus the session client's own cases.
// Their tokens (such as "host") occur in ordinary plan text, so the setup and
// mode tests do not use them.
func ClientHostileAtURLs() []string {
	return append([]string{
		"u:SECRETPW@host:8787", "https://u:SECRETPW@host%zz", "https://u:SECRETPW@[::1",
		"user9:p/ss9@h1", "user9:p?ss9@h1", "user9:p#ss9@h1",
	}, HostileAtURLs()...)
}

// CredTokens are the pieces of a hostile url a leak would show: split on the
// url punctuation and white space, kept when two bytes or longer.
func CredTokens(raw string) []string {
	var out []string
	for _, tok := range strings.FieldsFunc(raw, func(r rune) bool {
		return strings.ContainsRune(":/?#@\\", r) || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	}) {
		if len(tok) >= 2 {
			out = append(out, tok)
		}
	}
	return out
}
