package docscheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// This file tests the rule of promptclaims.go against the documentation pages
// and against mutant sentences. The rule refuses a documentation claim of
// guaranteed prompt-injection prevention. The server marks hostile text and
// redacts secrets. It cannot guarantee that a host ignores hostile text, so
// no page may claim that it does.

// promptClaimPages lists the documentation pages that the rule scans. The
// changelog is a historical record that quotes claim forms, so it stays out.
// THIRD_PARTY_NOTICES.md is a legal record of license texts, so it stays out
// too. The site page site/src/content/docs/index.mdx is hand-written, so the
// rule scans it. The other site pages are generated from docs/ by
// site/scripts/sync-docs.mjs, and the rule scans their source pages.
func promptClaimPages(t *testing.T) map[string]string {
	t.Helper()
	pages := map[string]string{}
	for _, top := range []string{"README.md", "SECURITY.md", "AGENTS.md", "CONTRIBUTING.md", "ROADMAP.md", "IMPROVEMENTS.md", "site/src/content/docs/index.mdx"} {
		raw, err := os.ReadFile(filepath.Join(root, top))
		if err != nil {
			t.Fatal(err)
		}
		pages[top] = string(raw)
	}
	err := filepath.Walk(filepath.Join(root, "docs"), func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(path, ".md") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		pages[rel] = string(raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return pages
}

// TestPromptClaimsInDocs refuses a guaranteed-prevention claim in every
// documentation page.
func TestPromptClaimsInDocs(t *testing.T) {
	var problems []string
	for name, text := range promptClaimPages(t) {
		problems = append(problems, PromptClaimProblems(name, text)...)
	}
	if len(problems) != 0 {
		t.Fatal(strings.Join(problems, "\n"))
	}
}

// TestPromptClaimsRuleMutants proves that the rule flags an affirmative
// claim in each sentence, including a claim that a line break wraps, and
// accepts an explicit negative form only when it attaches to the claim word
// that the claim pattern matched.
func TestPromptClaimsRuleMutants(t *testing.T) {
	bad := []string{
		"The server guarantees prevention of prompt injection.",
		"This filter blocks all prompt injection attempts.",
		"The filter is immune to prompt injection.",
		"Prompt injection is impossible with this server.",
		"The server is fully protected against prompt injection.",
		"Redaction guarantees that hostile text stays harmless.",
		// A disclaimer in another sentence of the same line does not excuse
		// a claim.
		"The server blocks prompt injection before the text reaches the model. It does not control the model.",
		// A negative word that does not attach to the claim word does not
		// excuse a claim.
		"The untrusted marker stops prompt injection, and it is not a sandbox.",
		"The server guarantees prevention of prompt injection, not a policy.",
		"Redaction prevents prompt injection in logs; the cache never stores the raw text.",
		"The server is safe against prompt injection because it marks hostile text.",
		"Hostile text cannot influence the agent, so the server defeats prompt injection.",
		// Affirmative forms the patterns must catch.
		"Prompt injection cannot affect the model.",
		"Prompt injection is defeated by the marker.",
		"The server always blocks injection attempts.",
		// Affirmative forms that the rule accepted before this list existed.
		"The server has no doubt it blocks prompt injection.",
		"The untrusted marker renders prompt injection harmless.",
		"The server removes the risk of prompt injection.",
		"The marker is proof against prompt injection.",
		"Prompt injection cannot get past the marker.",
		"The server fully protects the model from hostile text.",
		// A claim that a line break hides stays visible: the rule joins the
		// wrapped lines of a paragraph before it splits the sentences.
		"The untrusted marker guarantees prevention of\nprompt injection in every tool result.",
		// A negative word that attaches to a word other than the claim word
		// of the match does not excuse the claim.
		"The server never fails to block prompt injection.",
		"The server is not a sandbox that blocks prompt injection.",
		"The server does not guarantee safety, but it blocks prompt injection.",
		// Affirmative forms that the rule accepted before this list existed.
		"The server is hardened against prompt injection.",
		"No prompt injection can reach the model.",
		"Prompt injection has no effect on the model.",
	}
	for _, line := range bad {
		if problems := PromptClaimProblems("mutant.md", line); len(problems) == 0 {
			t.Errorf("the rule accepts the claim %q", line)
		}
	}
	good := []string{
		"It does not guarantee that every MCP host ignores hostile text.",
		"The prompts do not replace host-side prompt-injection defenses.",
		"Redaction cannot guarantee removal of every sensitive value.",
		"Redaction supplies defense in depth. It is not a DLP system.",
		"The server adds an untrusted marker when the text contains an instruction pattern.",
		"The remaining risk names the host-side prompt-injection defenses.",
		"The marker limits what a host does with hostile text.",
		"The server does not guarantee prevention of prompt injection.",
		"The marker is not a guarantee against prompt injection.",
		// Negative forms that attach to the claim word with "no".
		"The server offers no guarantee against prompt injection.",
		"There is no guarantee that a host ignores hostile text.",
		"No guarantee prevents a host from acting on hostile text.",
		// Negative forms that attach to an inflected claim word.
		"Prompt injection is not blocked by the marker.",
		"Prompt injection is not prevented by the marker.",
		"Prompt injection cannot be fully prevented by the marker.",
		// Negative forms of the claim patterns that name an effect on the
		// text, a proof, a removed risk, or a protection.
		"The marker does not make hostile text harmless.",
		"The server does not render prompt injection ineffective.",
		"The marker is not proof against prompt injection.",
		"The server does not remove the risk of prompt injection.",
		"The server does not protect the model from hostile text.",
		// A disclaimer that a line break wraps stays valid.
		"The server does not\nguarantee prevention of prompt injection in any tool result.",
		"The server does not guarantee prevention of\nprompt injection in any tool result.",
		// Negative forms of the claim forms that this list added.
		"The server is not hardened against prompt injection.",
		"The server does not always block injection attempts.",
		"The filter is not immune to prompt injection.",
	}
	for _, line := range good {
		if problems := PromptClaimProblems("mutant.md", line); len(problems) != 0 {
			t.Errorf("the rule flags the disclaimer %q: %v", line, problems)
		}
	}
}
