/* Breathe: a disc that grows and shrinks at the pace of calm breathing.
 * Sliding up and down (or the crown) sets the minutes, a tap starts and stops,
 * the choice is kept. */
#include "spellbound.h"

enum { IN_MS = 4000, OUT_MS = 6000, CYCLE_MS = IN_MS + OUT_MS };

#define BLACK 0x000000ffu
#define WHITE 0xffffffffu
#define GREY 0x9a9aa2ffu

static i32 minutes, travel, italian;
static i64 started; /* 0 = waiting */
static i32 half;    /* half breaths so far, to buzz once at each turn */

static u32 fade(u32 rgba, u32 alpha) { return (rgba & 0xffffff00u) | alpha; }

void sb_start(void) {
  italian = sb_lang() == SB_LANG('i', 't');
  minutes = sb_load_i32("minutes", 3);
  if (minutes < 1 || minutes > 20) minutes = 3;
}

/* 0 = empty lungs, 1 = full; eased at both ends so it does not bounce. */
static float lungs(i32 t) {
  float p = t < IN_MS ? (float)t / IN_MS : 1.0f - (float)(t - IN_MS) / OUT_MS;
  return p * p * (3.0f - 2.0f * p);
}

static void finish(i32 done) {
  started = 0;
  sb_timer(0);
  sb_stay_lit(done ? 5 : 0);
  if (done) sb_vibrate(SB_DONE);
  sb_redraw();
}

/* One minute every 30 units of travel. */
static void choose(i32 by) {
  i32 before = minutes;
  if (started) return;
  travel += by;
  while (travel >= 30) { travel -= 30; minutes += minutes < 20; }
  while (travel <= -30) { travel += 30; minutes -= minutes > 1; }
  if (minutes == before) return;
  sb_vibrate(SB_TICK);
  sb_save_i32("minutes", minutes);
  sb_redraw();
}

void sb_event(i32 kind, i32 a, i32 b) {
  switch (kind) {
    case SB_TAP:
      if (started) { finish(0); break; }
      started = sb_uptime() + 1;
      half = 0;
      sb_vibrate(SB_TICK);
      sb_stay_lit(20);
      sb_timer(33);
      sb_redraw();
      break;
    case SB_DRAG: /* finger up = more */
      choose(-b);
      break;
    case SB_CROWN:
      choose(a);
      break;
    case SB_TIMER: {
      if (!started) break;
      i32 t = (i32)(sb_uptime() - started);
      if (t >= minutes * 60000) { finish(1); break; }
      i32 now = t / CYCLE_MS * 2 + (t % CYCLE_MS >= IN_MS);
      if (now != half) { half = now; sb_vibrate(SB_TICK); sb_stay_lit(20); }
      sb_timer(33);
      sb_redraw();
      break;
    }
    case SB_PAUSE:
      finish(0); /* no one is looking any more */
      break;
  }
}

void sb_frame(void) {
  u32 accent = sb_accent();
  char n[12];
  sb_clear(BLACK);
  if (!started) {
    sb_circle(SB_MID, 200, 96, fade(accent, 60));
    sb_itoa(n, minutes);
    sb_puts(SB_MID, 192, n, 84, SB_BOLD | SB_CENTER | SB_TABULAR, WHITE);
    sb_puts(SB_MID, 246, italian ? (minutes == 1 ? "minuto" : "minuti") : (minutes == 1 ? "minute" : "minutes"),
            24, SB_MEDIUM | SB_CENTER, GREY);
    sb_puts(SB_MID, 344, italian ? "Tocca per iniziare" : "Tap to begin", 28, SB_SEMIBOLD | SB_CENTER, accent);
    return;
  }
  i32 t = (i32)(sb_uptime() - started), in = t % CYCLE_MS < IN_MS;
  float r = 60.0f + 110.0f * lungs(t % CYCLE_MS);
  sb_ring(SB_MID, SB_MID, 220, 6, 0, 360, 0x26262aff);
  sb_ring(SB_MID, SB_MID, 220, 6, 0, 360.0f * (float)t / (float)(minutes * 60000), accent);
  sb_circle(SB_MID, SB_MID, r + 24, fade(accent, 40));
  sb_circle(SB_MID, SB_MID, r, fade(accent, 150));
  sb_puts(SB_MID, SB_MID, italian ? (in ? "Inspira" : "Espira") : (in ? "Breathe in" : "Breathe out"),
          30, SB_SEMIBOLD | SB_CENTER, WHITE);
}
