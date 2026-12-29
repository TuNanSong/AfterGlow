package decryptor

import (
	"crypto/sha256"
	"encoding/base64"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

var (
	styleRe  = regexp.MustCompile(`(?s)<style>(.*?)</style>`)
	scriptRe = regexp.MustCompile(`(?s)<script>(.*?)</script>`)
)

func TestOfflineDecryptorSecurityHardeningAndCSPHashes(t *testing.T) {
	html := string(HTMLBytes())
	if len(html) == 0 {
		t.Fatal("embedded offline decryptor HTML is empty")
	}
	if len(SHA256Hex()) != 64 {
		t.Fatalf("unexpected sha256 length: %s", SHA256Hex())
	}

	// Compute exact SHA-256 CSP hashes of the inline <style> and <script> blocks
	styleMatch := styleRe.FindStringSubmatch(html)
	scriptMatch := scriptRe.FindStringSubmatch(html)
	if len(styleMatch) != 2 || len(scriptMatch) != 2 {
		t.Fatal("failed to locate single inline <style> and <script> blocks")
	}
	styleSum := sha256.Sum256([]byte(styleMatch[1]))
	scriptSum := sha256.Sum256([]byte(scriptMatch[1]))
	wantStyleCSP := "style-src 'sha256-" + base64.StdEncoding.EncodeToString(styleSum[:]) + "'"
	wantScriptCSP := "script-src 'sha256-" + base64.StdEncoding.EncodeToString(scriptSum[:]) + "'"

	// Enforce strict zero-network, zero-unsafe-inline CSP with exact content hashes
	requiredCSP := []string{
		`http-equiv="Content-Security-Policy"`,
		`default-src 'none'`,
		`connect-src 'none'`,
		`form-action 'none'`,
		`base-uri 'none'`,
		`frame-ancestors 'none'`,
		wantStyleCSP,
		wantScriptCSP,
	}
	for _, req := range requiredCSP {
		if !strings.Contains(html, req) {
			t.Errorf("offline decryptor CSP missing required directive %q", req)
		}
	}

	// Must NOT contain unsafe-inline, external URLs, unsafe DOM sinks, or network/storage APIs
	forbidden := []string{
		"unsafe-inline",
		"unsafe-eval",
		"http://",
		"https://",
		"innerHTML",
		"outerHTML",
		"insertAdjacentHTML",
		"document.write",
		"eval(",
		"new Function",
		"fetch(",
		"XMLHttpRequest",
		"WebSocket",
		"sendBeacon",
		"EventSource",
		"importScripts",
		"localStorage",
		"sessionStorage",
	}
	for _, bad := range forbidden {
		if strings.Contains(html, bad) {
			t.Errorf("offline decryptor contains forbidden pattern %q", bad)
		}
	}
}

func TestOfflineDecryptorCrossLanguageInterop(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available in PATH; skipping cross-language Web Crypto interop test")
	}
	cmd := exec.Command(nodePath, "verify_cross_lang.mjs")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("cross-language Web Crypto test failed: %v\noutput:\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "CROSS_LANGUAGE_INTEROP_OK") {
		t.Fatalf("unexpected output from verify_cross_lang.mjs:\n%s", string(out))
	}
}
