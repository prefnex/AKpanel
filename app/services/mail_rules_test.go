package services

import (
	"strings"
	"testing"
)

func TestComposeSieve(t *testing.T) {
	rules := MailboxRules{
		Spam: SpamPolicy{Enabled: true, JunkScore: 5, DeleteScore: 12},
		Filters: []MailFilter{{
			Name: "Invoices", Enabled: true, Match: "any",
			Conditions: []MailCondition{{Field: "from", Op: "ends", Value: "@billing.example.com"}, {Field: "subject", Op: "contains", Value: `Invoice "Q1"`}},
			Actions:    []MailAction{{Type: "fileinto", Value: "Invoices"}, {Type: "mark_read"}, {Type: "stop"}},
		}, {
			Name: "Big", Enabled: true, Match: "all",
			Conditions: []MailCondition{{Field: "size", Op: "over", Value: "10M"}},
			Actions:    []MailAction{{Type: "copy", Value: "archive@example.org"}},
		}},
	}
	for i := range rules.Filters {
		if err := validateMailFilter(&rules.Filters[i]); err != nil {
			t.Fatal(err)
		}
	}
	auto := &Autoresponder{Email: "a@x.test", Subject: "Away", Body: "Back soon", IntervalDS: 1, Enabled: true, StartsAt: "2026-12-01", EndsAt: "2026-12-10"}
	out := composeSieve("a@x.test", rules, auto)
	for _, want := range []string{
		`require ["fileinto", "mailbox", "copy", "imap4flags", "vacation", "date", "relational"];`,
		`header :contains "X-Spam-Level" "************"`,
		`address :matches "From" "*@billing.example.com"`,
		`header :contains "Subject" "Invoice \"Q1\""`,
		`fileinto :create "Invoices";`,
		`redirect :copy "archive@example.org";`,
		`currentdate :value "ge" "date" "2026-12-01"`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	if composeSieve("a@x.test", MailboxRules{}, nil) != "" {
		t.Fatal("empty rules should give no script")
	}
	bad := MailFilter{Name: "x", Conditions: []MailCondition{{Field: "from", Op: "contains", Value: "a"}}, Actions: []MailAction{{Type: "fileinto", Value: "../etc"}}}
	if validateMailFilter(&bad) == nil {
		t.Fatal("folder traversal accepted")
	}
}
