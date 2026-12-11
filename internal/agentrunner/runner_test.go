package agentrunner

import "testing"

func TestTitleFromPromptMatchesNode(t *testing.T) {
	cases := map[string]string{
		"Please fix the login bug.":                                                                             "Fix the login bug",
		"```js\nconsole.log(1)\n```\nAdd a README":                                                              "Add a README",
		"Can you help me write a function that parses JSON files quickly and safely?":                           "Write a function that parses JSON files quickly",
		"Implement a comprehensive authentication system with session management and role based access control": "Implement a comprehensive authentication system with",
		"# Heading\n\n[link text](https://example.com) and `code`":                                              "Heading link text and code",
		"   ":                              "New chat",
		"Hi! how are you? second sentence": "Hi",
		"I need you to review this PR, then ship it. Thanks!":                              "Review this PR, then ship it",
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa": "Aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"Check https://example.com/foo_bar?x=1#frag now":                                   "Check https://example.com/foo bar?x=1 frag now",
	}
	for input, want := range cases {
		if got := titleFromPrompt(input); got != want {
			t.Errorf("titleFromPrompt(%q) = %q, want %q", input, got, want)
		}
	}
}
