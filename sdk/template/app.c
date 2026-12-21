/* Counter: tap to count, hold to start again. A starting point for a new app:
 * keep the order of the parts, replace what is in them.
 *
 * The rule that keeps an app right: events change the state, the frame draws
 * the state, and neither does the other's work. */
#include "spellbound.h"

/* ---- 1. Look: every colour and size once ---- */
#define BLACK 0x000000ffu /* pixels are off: battery */
#define WHITE 0xffffffffu
#define GREY 0x9a9aa2ffu
enum { BIG = 120, SMALL = 28, MAX_COUNT = 9999 };

/* ---- 2. State: everything the app knows, nothing that can be computed ---- */
static i32 count;
static i32 italian;

/* ---- 3. Words: all texts together, so a language is one more column ---- */
enum { W_TAP, W_HOLD };
static const char *const words[][2] = {
  [W_TAP] = {"Tap to count", "Tocca per contare"},
  [W_HOLD] = {"Hold to reset", "Tieni per azzerare"},
};
static const char *say(i32 w) { return words[w][italian]; }

/* ---- 4. Storage: what comes back is checked like any input ---- */
static void load(void) {
  count = sb_load_i32("count", 0);
  if (count < 0 || count > MAX_COUNT) count = 0;
}

/* ---- 5. Actions: the only place where the state changes ---- */
static void set_count(i32 to, i32 cue) {
  if (to < 0 || to > MAX_COUNT || to == count) return;
  count = to;
  sb_save_i32("count", count);
  sb_vibrate(cue);
  sb_redraw();
}

/* ---- 6. Events: which gesture is which action ---- */
void sb_start(void) {
  italian = sb_lang() == SB_LANG('i', 't');
  load();
}

void sb_event(i32 kind, i32 a, i32 b) {
  (void)a;
  (void)b;
  switch (kind) {
    case SB_TAP: set_count(count + 1, SB_TICK); break;
    case SB_LONG_PRESS: set_count(0, SB_DONE); break;
  }
}

/* ---- 7. Frame: the whole picture from the state, changing nothing ---- */
void sb_frame(void) {
  char number[12];
  sb_itoa(number, count);
  sb_clear(BLACK);
  sb_puts(SB_MID, 206, number, BIG, SB_BOLD | SB_CENTER | SB_TABULAR, WHITE);
  sb_puts(SB_MID, 316, say(W_TAP), SMALL, SB_SEMIBOLD | SB_CENTER, sb_accent());
  if (count) sb_puts(SB_MID, 362, say(W_HOLD), 24, SB_MEDIUM | SB_CENTER, GREY);
}
