/* Tea: a countdown. Slide up and down for the minutes, tap to start, tap to
 * stop. The end is stored as a time of day, so it is still right when the app
 * opens again. It cannot ring while it is closed: no app can. */
#include "spellbound.h"

#define BLACK 0x000000ffu
#define WHITE 0xffffffffu
#define GREY 0x9a9aa2ffu
#define TRACK 0x26262affu

enum { MAX_MINUTES = 60, STEP = 24 };
enum { READY, RUNNING, DONE };

static i32 minutes, travel, italian, state;
static i64 end; /* Unix time, ms; 0 = not running */

static void store_end(i64 t) { end = t; sb_kv_set("end", 3, &end, sizeof end); }

static i32 left_ms(void) {
  i64 left = end - sb_now();
  i64 most = (i64)minutes * 60000; /* the clock may have been set back meanwhile */
  return (i32)(left < 0 ? 0 : left > most ? most : left);
}

/* Wakes when the shown second changes, not thirty times a second. */
static void next_second(void) { sb_timer(left_ms() % 1000 + 1); }

void sb_start(void) {
  italian = sb_lang() == SB_LANG('i', 't');
  minutes = sb_load_i32("minutes", 4);
  if (minutes < 1 || minutes > MAX_MINUTES) minutes = 4;
  if (sb_kv_get("end", 3, &end, sizeof end) != sizeof end) end = 0;
  if (end) {
    state = left_ms() ? RUNNING : DONE;
    if (state == RUNNING) next_second();
  }
}

static void choose(i32 by) {
  i32 before = minutes;
  if (state != READY) return;
  travel += by;
  while (travel >= STEP) { travel -= STEP; minutes += minutes < MAX_MINUTES; }
  while (travel <= -STEP) { travel += STEP; minutes -= minutes > 1; }
  if (minutes == before) return;
  sb_vibrate(SB_TICK);
  sb_save_i32("minutes", minutes);
  sb_redraw();
}

void sb_event(i32 kind, i32 a, i32 b) {
  switch (kind) {
    case SB_DRAG: choose(-b); break;
    case SB_DRAG_END: travel = 0; break;
    case SB_CROWN: choose(a); break;
    case SB_TAP:
      if (state == READY) {
        state = RUNNING;
        store_end(sb_now() + (i64)minutes * 60000);
        next_second();
      } else {
        state = READY;
        store_end(0);
        sb_timer(0);
      }
      sb_vibrate(SB_TICK);
      sb_redraw();
      break;
    case SB_TIMER:
    case SB_RESUME:
      if (state != RUNNING) break;
      if (left_ms()) {
        next_second();
      } else {
        state = DONE;
        sb_vibrate(SB_DONE);
      }
      sb_redraw();
      break;
  }
}

static void clock_text(char *p, i32 seconds) {
  u32 n = sb_itoa(p, seconds / 60);
  p[n++] = ':';
  p[n++] = (char)('0' + seconds % 60 / 10);
  p[n++] = (char)('0' + seconds % 10);
  p[n] = 0;
}

void sb_frame(void) {
  u32 accent = sb_accent();
  char t[16];
  sb_clear(BLACK);
  sb_ring(SB_MID, SB_MID, 214, 14, 0, 360, TRACK);
  if (state == DONE) {
    sb_ring(SB_MID, SB_MID, 214, 14, 0, 360, accent);
    sb_puts(SB_MID, 210, italian ? "Pronto" : "Ready", 64, SB_BOLD | SB_CENTER, WHITE);
    sb_puts(SB_MID, 300, italian ? "Tocca per chiudere" : "Tap to dismiss", 28, SB_MEDIUM | SB_CENTER, GREY);
    return;
  }
  i32 running = state == RUNNING, ms = running ? left_ms() : minutes * 60000;
  if (running) sb_ring(SB_MID, SB_MID, 214, 14, 0, 360.0f * (float)ms / (float)(minutes * 60000), accent);
  clock_text(t, (ms + 999) / 1000);
  sb_puts(SB_MID, 210, t, 100, SB_BOLD | SB_CENTER | SB_TABULAR, WHITE);
  sb_puts(SB_MID, 300, running ? (italian ? "Tocca per fermare" : "Tap to stop")
                               : (italian ? "Tocca per avviare" : "Tap to start"),
          28, SB_SEMIBOLD | SB_CENTER, running ? GREY : accent);
}
