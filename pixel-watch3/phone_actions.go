//go:build linux

package main

import (
	"errors"
	"strings"
)

// Acting on a phone notification from the watch: one of its actions (Answer,
// Decline, Mark as read…) or a reply to an action that takes text. The phone
// runs the action's own PendingIntent, so nothing here needs a permission on
// the phone beyond notification access.

// errPhoneAway is returned when no authenticated companion session is up.
var errPhoneAway = errors.New("phone not connected")

// phoneSender is the BLE session, replaced in tests.
var phoneSender = func(rt *osRuntime) func(kind uint8, payload []byte) error {
	if rt == nil {
		return nil
	}
	if srv := rt.ble.Load(); srv != nil {
		return srv.sendToPhone
	}
	return nil
}

// phoneAction runs action index of the phone notification id.
func phoneAction(rt *osRuntime, id uint32, index int) error {
	send := phoneSender(rt)
	if send == nil || id == 0 || index < 0 || index > 3 {
		return errPhoneAway
	}
	return send(msgNotifyAction, encodeNotifyAction(id, uint8(index)))
}

// phoneReply answers action index (one that takes text) with text.
func phoneReply(rt *osRuntime, id uint32, index int, text string) error {
	send := phoneSender(rt)
	if send == nil || id == 0 || index < 0 || index > 3 || strings.TrimSpace(text) == "" {
		return errPhoneAway
	}
	return send(msgNotifyReply, encodeNotifyReply(id, uint8(index), text))
}

// isReplyAction says whether action i of a takes a typed reply.
func (a CachedAlert) isReplyAction(i int) bool {
	return i >= 0 && i < 8 && a.ReplyMask&(1<<uint(i)) != 0
}

// replyAction is the first action of a that takes text, or -1.
func (a CachedAlert) replyAction() int {
	for i := range a.Actions {
		if a.isReplyAction(i) {
			return i
		}
	}
	return -1
}

// callActions finds the answer and decline actions of an incoming call by
// their labels (the dialer's own words, in any of the languages below), and
// falls back to the dialer's order: decline first, answer second.
func (a CachedAlert) callActions() (answer, decline int) {
	answer, decline = -1, -1
	for i, l := range a.Actions {
		if a.isReplyAction(i) {
			continue
		}
		low := strings.ToLower(l)
		switch {
		case containsAny(low, "answer", "rispondi", "accept", "accetta", "antworten", "répondre", "responder", "contestar"):
			answer = i
		case containsAny(low, "decline", "rifiuta", "ignora", "ignore", "dismiss", "reject", "hang up", "riaggancia", "termina", "end call", "ablehnen", "refuser", "rechazar"):
			decline = i
		}
	}
	var plain []int
	for i := range a.Actions {
		if !a.isReplyAction(i) {
			plain = append(plain, i)
		}
	}
	if len(plain) == 2 {
		// One label known: the other button is the other answer.
		switch {
		case answer < 0 && decline < 0:
			decline, answer = plain[0], plain[1]
		case answer < 0:
			answer = plain[0] + plain[1] - decline
		case decline < 0:
			decline = plain[0] + plain[1] - answer
		}
	}
	return answer, decline
}

func containsAny(s string, words ...string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// quickReplies are the replies offered on the watch, in the UI language.
func quickReplies(lang string) []string {
	if lang == "it" {
		return []string{"Ok", "Sì", "No", "Ti richiamo dopo", "Sto arrivando", "Grazie!", "Sono occupato, ti scrivo dopo"}
	}
	return []string{"Ok", "Yes", "No", "I'll call you back", "On my way", "Thanks!", "Busy right now, I'll text you later"}
}
