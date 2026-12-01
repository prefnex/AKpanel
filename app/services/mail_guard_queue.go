package services

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os/exec"
	"sort"
	"strings"
)

// The Postfix queue grouped by sender: after an account was abused, thousands of spam
// messages can sit there retrying; the administrator sees who and removes them in one go.

// MailQueueSender is one sender's queued mail.
type MailQueueSender struct {
	Sender   string `json:"sender"`
	Account  string `json:"account"`
	Messages int    `json:"messages"`
	Rcpts    int    `json:"recipients"`
	Deferred int    `json:"deferred"`
	Reason   string `json:"reason,omitempty"` // one delivery error, as a sample
}

// MailQueueSummary is the queue at a glance.
type MailQueueSummary struct {
	Total   int               `json:"total"`
	Senders []MailQueueSender `json:"senders"`
}

type postqueueItem struct {
	QueueName  string `json:"queue_name"`
	QueueID    string `json:"queue_id"`
	Sender     string `json:"sender"`
	Recipients []struct {
		Address     string `json:"address"`
		DelayReason string `json:"delay_reason"`
	} `json:"recipients"`
}

func readPostqueue() []postqueueItem {
	out, err := exec.Command("postqueue", "-j").Output()
	if err != nil {
		return nil
	}
	var items []postqueueItem
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var it postqueueItem
		if json.Unmarshal(sc.Bytes(), &it) == nil {
			items = append(items, it)
		}
	}
	return items
}

// GetMailQueueSummary groups the queue by sender (account set = only that account's).
func GetMailQueueSummary(account string) MailQueueSummary {
	by := map[string]*MailQueueSender{}
	sum := MailQueueSummary{Senders: []MailQueueSender{}}
	for _, it := range readPostqueue() {
		sender := strings.ToLower(it.Sender)
		if sender == "" {
			sender = "<>"
		}
		acc := accountOfAddress(sender)
		if account != "" && acc != account {
			continue
		}
		sum.Total++
		s := by[sender]
		if s == nil {
			s = &MailQueueSender{Sender: sender, Account: acc}
			by[sender] = s
		}
		s.Messages++
		s.Rcpts += len(it.Recipients)
		if it.QueueName == "deferred" {
			s.Deferred++
		}
		for _, r := range it.Recipients {
			if s.Reason == "" && r.DelayReason != "" {
				s.Reason = r.DelayReason
				if len(s.Reason) > 240 {
					s.Reason = s.Reason[:240]
				}
			}
		}
	}
	for _, s := range by {
		sum.Senders = append(sum.Senders, *s)
	}
	sort.Slice(sum.Senders, func(i, j int) bool { return sum.Senders[i].Messages > sum.Senders[j].Messages })
	if len(sum.Senders) > 200 {
		sum.Senders = sum.Senders[:200]
	}
	return sum
}

// DeleteQueuedFrom removes every queued message of a sender; it returns how many.
func DeleteQueuedFrom(sender string) (int, error) {
	sender = strings.ToLower(strings.TrimSpace(sender))
	if sender == "" {
		return 0, fmt.Errorf("choose a sender")
	}
	var ids []string
	for _, it := range readPostqueue() {
		s := strings.ToLower(it.Sender)
		if s == "" {
			s = "<>"
		}
		if s == sender {
			ids = append(ids, it.QueueID)
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	cmd := exec.Command("postsuper", "-d", "-")
	cmd.Stdin = strings.NewReader(strings.Join(ids, "\n") + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		return 0, fmt.Errorf("postsuper: %s", strings.TrimSpace(string(out)))
	}
	return len(ids), nil
}
