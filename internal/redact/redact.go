// Package redact masks credentials in the command lines, paths and URLs a
// receipt quotes from agent logs, before they reach a pull request comment.
// It errs toward masking: a hidden harmless value costs a reader a little,
// a shown secret costs its owner a rotation.
package redact

import (
	"regexp"
	"strings"
)

const mask = "[REDACTED]"

// secretWords is what makes a name hold a secret in KEY=value, --flag value
// and JSON "key": "value", where a name is plainly a name. Short words also
// catch harmless names (--sort-key, --signal); that only hides a value.
const secretWords = `token|secret|pass|pwd|key|sig|credential|auth`

// headerName is a whole header-style name that ends in a secret word. Prose
// is full of "auth:" and "token:", so bare words do not count here.
const headerName = `(?:[a-z0-9]+-)*(?:authorization|cookie|api-?key)|(?:[a-z0-9]+-)+(?:token|secret|password)`

var (
	// PEM blocks, private keys or not, and a block cut off before its footer.
	pemBlock = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]+-----(?s:.*?)(?:-----END [A-Z0-9 ]+-----|$)`)

	// scheme://user:password@host, or a token alone as the user. The password
	// may itself hold an '@'.
	userinfo = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)([^\s/@:'"]+(?::[^\s/'"]*)?)@`)

	// Name: value headers, keeping the name and any auth scheme. Inside quotes
	// the value runs to the closing quote (a Cookie holds spaces and ';').
	headers = []*regexp.Regexp{headerRule(`'`, `[^'\r\n]+`), headerRule(`"`, `[^"\r\n]+`), headerRule(`(?:^|\s)`, `[^\s'"]+`)}

	// "key": "value" in JSON, also with the quotes escaped inside a shell
	// string.
	jsonKey = regexp.MustCompile(`(?i)(\\?"[a-z0-9_.-]*(?:` + secretWords + `)[a-z0-9_.-]*\\?"[ \t]*:[ \t]*\\?")((?:[^"\\]|\\[^"])+)`)

	// NAME=value, ?name=value, --flag=value.
	keyed = regexp.MustCompile(`(?i)([a-z0-9_.-]*(?:` + secretWords + `)[a-z0-9_.-]*=)('[^']*'|"[^"]*"|[^\s'"&]+)`)

	// --flag value. The value must not look like the next flag.
	flagged = regexp.MustCompile(`(?i)((?:^|\s)--?[a-z0-9_.-]*(?:` + secretWords + `)[a-z0-9_.-]*)([ \t]+)` +
		`('[^']*'|"[^"]*"|[^\s'"&-][^\s'"&]*)`)

	// A password given to a command's own short option. Only these commands
	// and case-sensitive, since -p, -u and -b mean other things elsewhere
	// (mkdir -p, ssh -p 22, git push -u, mysql -P 3306).
	options = []*regexp.Regexp{
		optionRule(`curl`, `-u[ \t]*|--user(?:[ \t]+|=)`),
		optionRule(`mysql\w*|mariadb[\w-]*|sshpass|(?:docker|podman|nerdctl) login`, `-p[ \t]*`),
		optionRule(`redis-cli`, `-a[ \t]*`),
		optionRule(`gh secret set`, `-b[ \t]*|--body(?:[ \t]+|=)`),
	}

	// Credentials with a provider's prefix, masked wherever they appear.
	provider = regexp.MustCompile(`\b(?:` +
		`sk-[A-Za-z0-9_-]{20,}|` + // Anthropic sk-ant-, OpenAI sk-, sk-proj-
		`gh[pousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{22,}|` +
		`glpat-[A-Za-z0-9_-]{20,}|` +
		`xox[abprs]-[A-Za-z0-9-]{10,}|` +
		`[rs]k_(?:live|test)_[A-Za-z0-9]{16,}|` +
		`(?:AKIA|ASIA)[A-Z0-9]{16}\b|` +
		`AIza[A-Za-z0-9_-]{35}|` +
		`npm_[A-Za-z0-9]{36}\b|` +
		`ph[cx]_[A-Za-z0-9]{20,}|` +
		`whsec_[A-Za-z0-9+/=_-]{24,}|` + // Stripe and Svix webhook secrets
		`dckr_pat_[A-Za-z0-9_-]{20,}|` +
		`hf_[A-Za-z0-9]{30,}|` +
		`eyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,})`)

	// Long base64-alphabet runs, judged by opaque.
	longRun = regexp.MustCompile(`[A-Za-z0-9+/=_-]{40,}`)
	word    = regexp.MustCompile(`[A-Z]?[a-z]{3,}`)

	secretName = regexp.MustCompile(`(?i)` + secretWords)
	// author and authority are not auth (Authorization is), and signals are
	// not sig (kill -SIGTERM 1234, --signal TERM).
	notSecret = strings.NewReplacer("authorization", "auth", "author", "",
		"signal", "", "sigterm", "", "sigkill", "", "sigint", "", "sighup", "")
)

// Scrub masks credentials and secrets in s (a shell command, path or URL)
// with "[REDACTED]".
func Scrub(s string) string {
	s = pemBlock.ReplaceAllString(s, mask)
	s = replace(s, userinfo, func(m []string) string {
		if m[2] == "git" { // ssh://git@github.com holds no secret
			return m[0]
		}
		return m[1] + mask + "@"
	})
	for _, re := range headers {
		s = re.ReplaceAllString(s, "${1}"+mask)
	}
	s = replace(s, jsonKey, func(m []string) string {
		if !isSecretName(m[1]) {
			return m[0]
		}
		return m[1] + mask
	})
	s = replace(s, keyed, func(m []string) string {
		if !isSecretName(m[1]) {
			return m[0]
		}
		return m[1] + maskValue(m[2])
	})
	s = replace(s, flagged, func(m []string) string {
		if !isSecretName(m[1]) {
			return m[0]
		}
		return m[1] + m[2] + maskValue(m[3])
	})
	for _, re := range options {
		s = replace(s, re, func(m []string) string { return m[1] + maskValue(m[2]) })
	}
	s = provider.ReplaceAllStringFunc(s, func(m string) string {
		// A bare sk- prefix also starts ordinary names (sk-learn-...); keys
		// mix cases and digits.
		if strings.HasPrefix(m, "sk-") && !strings.HasPrefix(m, "sk-ant-") && !mixedClasses(m) {
			return m
		}
		return mask
	})
	return longRun.ReplaceAllStringFunc(s, func(m string) string {
		if opaque(m) {
			return mask
		}
		return m
	})
}

// headerRule matches a header opened by open, its value in the value class.
func headerRule(open, value string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(` + open + `(?:` + headerName + `):[ \t]*(?:(?:bearer|basic|token|digest)[ \t]+)?)(` + value + `)`)
}

// optionRule matches the value of option opt (with its separator) in a
// command line that runs cmd, up to the next &&, ;, | or line break.
func optionRule(cmd, opt string) *regexp.Regexp {
	return regexp.MustCompile(`((?:^|[\s;&|(/])(?:` + cmd + `)\s(?:(?:[^;&|\n]|&[^&\n])*?\s)??(?:` + opt + `))` +
		`('[^']*'|"[^"]*"|[^\s'"-][^\s'"]*)`)
}

// replace is ReplaceAllStringFunc with the match's submatches.
func replace(s string, re *regexp.Regexp, fn func(m []string) string) string {
	return re.ReplaceAllStringFunc(s, func(match string) string { return fn(re.FindStringSubmatch(match)) })
}

func isSecretName(name string) bool {
	return secretName.MatchString(notSecret.Replace(strings.ToLower(name)))
}

// maskValue masks a value, keeping its quotes.
func maskValue(v string) string {
	switch {
	case strings.HasPrefix(v, "'"):
		return "'" + mask + "'"
	case strings.HasPrefix(v, `"`):
		return `"` + mask + `"`
	}
	return mask
}

func mixedClasses(s string) bool {
	var upper, lower, digit bool
	for i := 0; i < len(s); i++ {
		c := s[i]
		upper = upper || (c >= 'A' && c <= 'Z')
		lower = lower || (c >= 'a' && c <= 'z')
		digit = digit || (c >= '0' && c <= '9')
	}
	return upper && lower && digit
}

// opaque reports a run that looks generated rather than written: upper case,
// lower case and digits (so no hex digest qualifies), and less than half of it
// in words (a capital and three or more lower-case letters, or just the
// letters), which paths, identifiers and test names are made of.
//
// ponytail: about 1 in 150 random 40-character base64 runs reads as half
// words and is not masked (1 in 1000 at 64), and a lower-case-and-digit token
// with no prefix and no secret-shaped name is never masked; both need a
// keyword or prefix rule.
func opaque(s string) bool {
	if !mixedClasses(s) {
		return false
	}
	n := 0
	for _, w := range word.FindAllString(s, -1) {
		n += len(w)
	}
	return n*2 < len(s)
}
