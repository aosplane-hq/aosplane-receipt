package redact

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
)

// Every credential-shaped fixture is assembled at run time, so this file
// holds no literal a secret scanner would stop.
var (
	anthropicKey = "sk-" + "ant-" + "api03-" + strings.Repeat("aB3x", 24)
	openaiKey    = "sk-" + "proj-" + strings.Repeat("Q7rT", 12)
	openaiLegacy = "sk-" + strings.Repeat("aB3", 16)
	ghClassic    = "gh" + "p_" + strings.Repeat("a1", 18)
	ghApp        = "gh" + "s_" + strings.Repeat("Zz9", 12)
	ghFine       = "github" + "_pat_" + strings.Repeat("A1b", 25)
	gitlab       = "gl" + "pat-" + strings.Repeat("x9", 10)
	slack        = "xo" + "xb-" + "1234567890-" + strings.Repeat("ab", 12)
	stripe       = "sk" + "_live_" + strings.Repeat("a1B", 8)
	stripeRK     = "rk" + "_live_" + strings.Repeat("a1B", 8)
	awsID        = "AK" + "IA" + strings.Repeat("QX7Z", 4)
	awsSTS       = "AS" + "IA" + strings.Repeat("QX7Z", 4)
	google       = "AI" + "za" + strings.Repeat("Sy9", 11) + "xy"
	npmToken     = "np" + "m_" + strings.Repeat("a1", 18)
	posthog      = "ph" + "c_" + strings.Repeat("a1", 12)
	jwt          = "ey" + "JhbGciOiJIUzI1NiJ9" + "." + "ey" + "JzdWIiOiIxMjM0In0" + "." + strings.Repeat("Sg5", 10)
	pem          = "-----BEGIN " + "RSA PRIVATE KEY-----\n" + strings.Repeat("MIIEow"+strings.Repeat("Ab9", 20)+"\n", 3) +
		"-----END " + "RSA PRIVATE KEY-----"
	pw        = "s3" + "cr3t-" + "Value9"
	randomB64 = func() string {
		// Random base64 that is mostly not words; checked below.
		sum := sha256.Sum256([]byte("aosplane-receipt"))
		return base64.StdEncoding.EncodeToString(sum[:])[:43]
	}()
	hex40 = strings.Repeat("3f2a9c1b", 5)
	hex64 = strings.Repeat("3f2a9c1b", 8)

	// Short passwords: too short for the opaque fallback, no provider prefix.
	shortPw  = "S3" + "cretPw"
	hunter2  = "hun" + "ter2"
	webhook  = "wh" + "sec_" + strings.Repeat("aB3x", 8)
	dockerPA = "dc" + "kr_pat_" + strings.Repeat("aB3", 9)
	hfToken  = "h" + "f_" + strings.Repeat("aBcD", 9)
	sasSig   = "Ab" + "Cd%2Bef" + strings.Repeat("x9", 6) + "%3D"
)

func TestScrub(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		// Provider prefixes.
		{"anthropic", "ANTHROPIC=x claude -p hi " + anthropicKey, "ANTHROPIC=x claude -p hi [REDACTED]"},
		{"openai project", "echo " + openaiKey + " | pbcopy", "echo [REDACTED] | pbcopy"},
		{"openai legacy", "use " + openaiLegacy, "use [REDACTED]"},
		{"github classic", "git clone https://" + ghClassic + "@github.com/o/r.git", "git clone https://[REDACTED]@github.com/o/r.git"},
		{"github app", "gh api -X GET /repos " + ghApp, "gh api -X GET /repos [REDACTED]"},
		{"github fine-grained", ghFine, "[REDACTED]"},
		{"gitlab", "glab " + gitlab, "glab [REDACTED]"},
		{"slack", "slack-cli " + slack, "slack-cli [REDACTED]"},
		{"stripe sk", "stripe " + stripe, "stripe [REDACTED]"},
		{"stripe rk", "stripe " + stripeRK, "stripe [REDACTED]"},
		{"aws id", "aws configure set aws_access_key_id_x " + awsID, "aws configure set aws_access_key_id_x [REDACTED]"},
		{"aws sts id", awsSTS + " expired", "[REDACTED] expired"},
		{"google", "https://maps.googleapis.com/x?q=1&k=" + google, "https://maps.googleapis.com/x?q=1&k=[REDACTED]"},
		{"npm", "npm whoami " + npmToken, "npm whoami [REDACTED]"},
		{"posthog", "ph " + posthog, "ph [REDACTED]"},
		{"jwt", "decode " + jwt + " now", "decode [REDACTED] now"},
		{"stripe webhook", "echo " + webhook, "echo [REDACTED]"},
		{"docker pat", "echo " + dockerPA, "echo [REDACTED]"},
		{"hugging face", "echo " + hfToken, "echo [REDACTED]"},

		// A command's own password option.
		{"curl -u", "curl -u admin:" + shortPw + " https://x.io", "curl -u [REDACTED] https://x.io"},
		{"curl --user", "curl -fsS --user deploy:" + shortPw, "curl -fsS --user [REDACTED]"},
		{"curl --user=", "curl --user='deploy:" + shortPw + "' u", "curl --user='[REDACTED]' u"},
		{"mysql attached", "mysql -h db -u root -p" + shortPw + " app", "mysql -h db -u root -p[REDACTED] app"},
		{"mysql spaced", "mysql -p " + shortPw, "mysql -p [REDACTED]"},
		{"mysqldump path", "/usr/bin/mysqldump -p" + shortPw + " app > a.sql", "/usr/bin/mysqldump -p[REDACTED] app > a.sql"},
		{"docker login", "docker login -u me -p " + hunter2 + " ghcr.io", "docker login -u me -p [REDACTED] ghcr.io"},
		{"sshpass", "sshpass -p " + hunter2 + " ssh -p 22 host", "sshpass -p [REDACTED] ssh -p 22 host"},
		{"redis-cli", "redis-cli -h cache -a " + hunter2 + " ping", "redis-cli -h cache -a [REDACTED] ping"},
		{"gh secret body", "gh secret set DB_PASSWORD --body '" + hunter2 + "-prod'", "gh secret set DB_PASSWORD --body '[REDACTED]'"},
		{"gh secret -b", "gh secret set X -b " + webhook, "gh secret set X -b [REDACTED]"},
		{"gh secret -b short", "gh secret set X --repo o/r -b" + hunter2, "gh secret set X --repo o/r -b[REDACTED]"},
		{"gpg passphrase", "gpg --batch --passphrase " + hunter2 + " -d f.gpg", "gpg --batch --passphrase [REDACTED] -d f.gpg"},
		{"openssl pass", "openssl enc -d -aes-256-cbc -pass pass:" + hunter2 + " -in x", "openssl enc -d -aes-256-cbc -pass [REDACTED] -in x"},
		{"env pass", "DB_PASS=" + hunter2 + " ./run", "DB_PASS=[REDACTED] ./run"},
		{"env signing key", "SIGNING_KEY=abcd1234" + "efgh5678", "SIGNING_KEY=[REDACTED]"},
		{"azure sas", `curl "https://acct.blob.core.windows.net/c/b.txt?sv=2022-11-02&sp=r&se=2026-12-31T00:00:00Z&sig=` + sasSig + `"`,
			`curl "https://acct.blob.core.windows.net/c/b.txt?sv=2022-11-02&sp=r&se=2026-12-31T00:00:00Z&sig=[REDACTED]"`},
		{"url token user", "git clone https://" + hex40 + "@github.com/o/r.git", "git clone https://[REDACTED]@github.com/o/r.git"},

		// Headers, flags and assignments keep the name.
		{"bearer header", "curl -H 'Authorization: Bearer " + jwt + "' https://api.x.io", "curl -H 'Authorization: Bearer [REDACTED]' https://api.x.io"},
		{"token header", `curl -H "Authorization: token ` + pw + `" u`, `curl -H "Authorization: token [REDACTED]" u`},
		{"basic header no space", `curl --header "authorization:Basic ` + pw + `"`, `curl --header "authorization:Basic [REDACTED]"`},
		{"api key header", `curl -H "X-Api-Key: ` + pw + `" u`, `curl -H "X-Api-Key: [REDACTED]" u`},
		{"flag space", "tool --password " + pw + " --verbose", "tool --password [REDACTED] --verbose"},
		{"flag equals", "tool --api-key=" + pw + " run", "tool --api-key=[REDACTED] run"},
		{"flag quoted", "tool --secret '" + pw + " x' run", "tool --secret '[REDACTED]' run"},
		{"token flag", "deploy --token " + pw, "deploy --token [REDACTED]"},
		{"env", "export GITHUB_TOKEN=" + pw, "export GITHUB_TOKEN=[REDACTED]"},
		{"env single quoted", "DB_PASSWORD='" + pw + " x' ./run", "DB_PASSWORD='[REDACTED]' ./run"},
		{"env double quoted", `API_KEY="` + pw + `" npm start`, `API_KEY="[REDACTED]" npm start`},
		{"env passwd", "MYSQL_PASSWD=" + pw + " mysql", "MYSQL_PASSWD=[REDACTED] mysql"},
		{"env private key", "SSH_PRIVATE_KEY=" + pw, "SSH_PRIVATE_KEY=[REDACTED]"},
		{"env access key hex", "AWS_ACCESS_KEY=" + hex40, "AWS_ACCESS_KEY=[REDACTED]"},
		{"env credential", "GOOGLE_CREDENTIALS=" + pw + " gcloud", "GOOGLE_CREDENTIALS=[REDACTED] gcloud"},
		{"env auth", "NPM_AUTH=" + pw, "NPM_AUTH=[REDACTED]"},
		{"query param", "https://x.io/cb?access_token=" + pw + "&state=1", "https://x.io/cb?access_token=[REDACTED]&state=1"},
		{"json body", `curl -d '{"password":"` + pw + `"}'`, `curl -d '{"password":"[REDACTED]"}'`},

		// URL userinfo.
		{"url password", "psql postgres://app:" + pw + "@db.internal:5432/app", "psql postgres://[REDACTED]@db.internal:5432/app"},
		{"url password with at", "redis://u:p" + "@ss" + pw + "@cache:6379", "redis://[REDACTED]@cache:6379"},

		// PEM.
		{"pem", "printf '" + pem + "' > k", "printf '[REDACTED]' > k"},
		{"pem cut off", "cat <<EOF\n" + pem[:120], "cat <<EOF\n[REDACTED]"},

		// Fallback.
		{"opaque", "curl -d " + randomB64 + " u", "curl -d [REDACTED] u"},

		// Ordinary commands stay as they are.
		{"commit", `git commit -m "fix(auth): refresh token on 401"`, `git commit -m "fix(auth): refresh token on 401"`},
		{"go test", "go test ./...", "go test ./..."},
		{"long test name", "go test -run TestCost_Haiku55LongContext_Above100000PromptTokens ./internal/pricing", "go test -run TestCost_Haiku55LongContext_Above100000PromptTokens ./internal/pricing"},
		{"path", "/Users/me/.claude/projects/-work-demo--claude-worktrees-feature-x-0a1b2c/0f0e0d0c-1111-4222-8333-944455556666/tool-results/mcp-docsServer-search_docs-1700000000000-abc123.txt", ""},
		{"camel path", "Users/me/Code/MyApp2/Sources/MyApp2/ViewModels/LoginVM.swift", ""},
		{"java path", "src/main/java/com/Example/App2/Service/UserServiceImpl.java", ""},
		{"git sha1", "git show " + hex40, ""},
		{"sha256", "docker pull img@sha256:" + hex64, ""},
		{"upper hex", "echo " + strings.ToUpper(hex64), ""},
		{"scp remote", "git clone git@github.com:org/repo.git", ""},
		{"go install", "go install golang.org/x/tools/cmd/goimports@latest", ""},
		{"at in path", "open https://www.npmjs.com/package/@scope/pkg", ""},
		{"port", "curl http://localhost:8080/health", ""},
		{"author", "git log --author=alice --author bob", ""},
		// Masked even when the value is a $reference: a literal can start with $.
		{"env reference", "TOKEN=$GITHUB_TOKEN make deploy", "TOKEN=[REDACTED] make deploy"},
		{"header reference", `curl -H "Authorization: Bearer $TOKEN" https://api.github.com`, `curl -H "Authorization: Bearer [REDACTED]" https://api.github.com`},
		{"flag reference", `gh auth login --with-token "$TOKEN"`, `gh auth login --with-token "[REDACTED]"`},
		{"dollar literal in json", `curl -d '{"password":"$` + pw + `"}'`, `curl -d '{"password":"[REDACTED]"}'`},
		{"bcrypt bearer", "curl -H 'Authorization: Bearer $2y$10$" + pw + "' u", "curl -H 'Authorization: Bearer [REDACTED]' u"},
		{"semicolon and pipe in value", `curl -d "user=a&password=` + pw + `;cd|ef"`, `curl -d "user=a&password=[REDACTED]"`},
		{"cookie", `curl -H "Cookie: sid=` + pw + `; theme=dark" u`, `curl -H "Cookie: [REDACTED]" u`},
		{"set-cookie", "printf 'Set-Cookie: sid=" + pw + "; Path=/'", "printf 'Set-Cookie: [REDACTED]'"},
		{"gitlab private token header", `curl --header "PRIVATE-TOKEN: ` + pw + `" u`, `curl --header "PRIVATE-TOKEN: [REDACTED]" u`},
		{"x auth token header", `curl -H "X-Auth-Token: ` + pw + `" u`, `curl -H "X-Auth-Token: [REDACTED]" u`},
		{"azure api-key header", `curl -H "api-key: ` + pw + `" u`, `curl -H "api-key: [REDACTED]" u`},
		{"proxy authorization", "curl -H 'Proxy-Authorization: Basic " + pw + "' u", "curl -H 'Proxy-Authorization: Basic [REDACTED]' u"},
		{"header line in heredoc", "cat <<EOF\nAuthorization: Bearer " + pw + "\nEOF", "cat <<EOF\nAuthorization: Bearer [REDACTED]\nEOF"},
		{"escaped json", `curl -d "{\"api_key\":\"` + pw + `\"}"`, `curl -d "{\"api_key\":\"[REDACTED]\"}"`},
		{"json with space", `echo '{"client_secret": "` + pw + `"}'`, `echo '{"client_secret": "[REDACTED]"}'`},

		// Prose: bare words before a colon are not headers.
		{"commit scope", `git commit -m "fix(auth): handle expired token: retry"`, ""},
		{"commit prefix", `git commit -m "auth: rotate token: done"`, ""},
		{"echo token colon", `echo "token: rotate daily"`, ""},
		{"json author", `echo '{"author":"alice"}'`, ""},
		{"auth host port", "curl https://auth.example.com:8443/x", ""},
		{"grep keyword", `rg -n "api_key" internal/ && grep 'password:' f`, ""},
		{"sklearn", "pip install sk-learn-model-checkpoint-final-version", ""},
		{"next flag", "docker login --password-stdin -u me", ""},
		{"sed", "sed -i 's/foo/bar/' file.go", ""},

		// -p, -u, -a and -b mean other things outside the commands above.
		{"mkdir -p", "mkdir -p dir", ""},
		{"git add -p", "git add -p", ""},
		{"ssh port", "ssh -p 22 host", ""},
		{"git push -u", "git push -u origin feat", ""},
		{"docker run -u", "docker run -u 1000:1000 img", ""},
		{"mysql port", "mysql -h db -P 3306 --port 3306 app", ""},
		{"mysql prompt", `mysql -u root -p -e "select 1"`, ""},
		{"mysql then mkdir", "mysql -h db app && mkdir -p out", ""},
		{"curl then push", "curl -o f https://x.io && git push -u origin feat", ""},
		{"curl user agent", "curl --user-agent 'x' https://x.io", ""},
		{"gh pr body", "gh pr create --body 'fix it' -b main", ""},
		{"ssh url", "git clone ssh://git@github.com/o/r.git", ""},
		{"kill signal", "kill -SIGTERM 1234 && timeout --signal TERM 5 make", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.want
			if want == "" {
				want = tc.in
			}
			got := Scrub(tc.in)
			if got != want {
				t.Errorf("Scrub(%q)\n got %q\nwant %q", tc.in, got, want)
			}
			if again := Scrub(got); again != got {
				t.Errorf("not idempotent: %q -> %q", got, again)
			}
		})
	}
}

func TestOpaqueFixture(t *testing.T) {
	// The fallback fixture must stand for a random secret, not a lucky word.
	if !mixedClasses(randomB64) || len(randomB64) < 40 {
		t.Fatalf("fixture %q is not mixed-class base64 of 40+ characters", randomB64)
	}
}
