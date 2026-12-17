//go:build linux

package main

import (
	"math"
	"strings"
)

// The actions of a notification, as round buttons along the bottom of the
// screen: the space they used to take as full-width buttons goes to the text.
// Each shows what it does as an icon; a long press says it in the phone's words.

// actionIcons maps words of an action's label to an icon, first match wins.
// The phone sends only the label its app wrote, in the phone's language.
var actionIcons = []struct {
	icon  IconID
	words []string
}{
	{IconSound, []string{"unmute", "riattiva", "audio"}},
	{IconMute, []string{"mute", "silenzia", "disattiva", "stumm", "silenciar", "muet"}},
	{IconArchive, []string{"archiv"}},
	{IconTrash, []string{"delete", "elimina", "cancella", "cestin", "trash", "remove", "rimuovi", "löschen", "supprimer"}},
	{IconClose, []string{"spam", "block", "blocca"}},
	{IconMarkRead, []string{"read", "lett", "gelesen", "comme lu", "leíd"}},
	{IconThumbUp, []string{"like", "mi piace", "thumb", "👍"}},
	{IconHeart, []string{"love", "❤", "react", "reagisci"}},
	{IconAlarms, []string{"snooze", "posticipa", "remind", "ricorda", "later", "più tardi"}},
	{IconCall, []string{"call", "chiama", "anrufen", "appeler", "llamar"}},
	{IconNavigation, []string{"direction", "indicazioni", "naviga", "route"}},
	{IconMapPin, []string{"map", "mappa", "track", "traccia", "posizione"}},
	{IconCopy, []string{"copy", "copia", "kopieren", "copier"}},
	{IconShare, []string{"share", "condividi", "inoltra", "forward", "teilen", "partager"}},
	{IconUpdates, []string{"download", "scarica", "update", "aggiorna", "install"}},
	{IconRestart, []string{"retry", "riprova", "again"}},
	{IconPause, []string{"pause", "pausa"}},
	{IconPlay, []string{"play", "riproduci", "resume", "riprendi", "listen", "ascolta"}},
	{IconPlus, []string{"add", "aggiungi", "join", "partecipa"}},
	{IconClose, []string{"dismiss", "ignor", "cancel", "annulla", "close", "chiudi", "stop", "interrompi", "termina", "decline", "rifiuta", "reject", "disconnect", "disconnetti", "turn off"}},
	{IconCheck, []string{"done", "fatto", "complet", "confirm", "conferma", "accept", "accetta", "approve", "approva", "allow", "consenti"}},
	{IconReply, []string{"reply", "rispondi", "antworten", "répondre", "responder"}},
	{IconComment, []string{"message", "messaggio", "chat", "comment", "write", "scrivi"}},
	{IconSettings, []string{"setting", "impostazioni", "manage", "gestisci"}},
	{IconOpen, []string{"open", "apri", "view", "visualizza", "show", "mostra", "vedi", "details", "dettagli", "öffnen", "ouvrir"}},
}

// actionIcon is the picture of an action; IconNone if its label says nothing
// known, and the button then shows the label's first letter.
func actionIcon(label string, reply bool) IconID {
	if reply {
		return IconReply
	}
	low := strings.ToLower(strings.TrimSpace(label))
	if low == "ok" || low == "sì" || low == "yes" {
		return IconCheck
	}
	if low == "no" {
		return IconClose
	}
	for _, a := range actionIcons {
		if containsAny(low, a.words...) {
			return a.icon
		}
	}
	return IconNone
}

// arcRow places n round buttons side by side along the bottom of the disc, and
// returns the height at which the space above them ends.
func (c *sceneCtx) arcRow(n int) (rects []Rect, top int) {
	if n == 0 {
		return nil, c.m.H - c.dp(34)
	}
	d := c.dp(60)
	radius := c.m.R - float64(d)/2 - float64(c.dp(12))
	step := 2 * math.Asin(float64(d+c.dp(12))/2/radius) // neighbours a finger's breadth apart
	top = c.m.H
	for i := 0; i < n; i++ {
		sin, cos := math.Sincos((float64(i) - float64(n-1)/2) * step)
		r := Rect{int(math.Round(c.m.CX+radius*sin)) - d/2, int(math.Round(c.m.CY+radius*cos)) - d/2, d, d}
		rects = append(rects, r)
		top = min(top, r.Y)
	}
	return rects, top - c.dp(6)
}
