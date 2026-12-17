/* One module for the sandbox tests: the first tap's x says what to do. */
#include "../../../../sdk/spellbound.h"

static i32 frames, flood;
static u8 big[64];

static void note(const char *k, i32 v) { sb_save_i32(k, v); }
__attribute__((noinline)) static i32 deep(i32 n) { volatile i32 x = n; return n < 0 ? 0 : deep(x & 7) + x; }

void sb_start(void) { note("starts", sb_load_i32("starts", 0) + 1); }

void sb_frame(void) {
  frames++;
  sb_clear(0x000000ff);
  sb_rect(1, 2, 3, 4, 5, 0x11223344);
  sb_puts(228, 228, "ciao \xc3\xa8", 30, SB_BOLD | SB_CENTER, 0xffffffff);
  sb_circle(__builtin_nanf(""), 0, 1, 0xffffffff); /* dropped */
  for (i32 i = 0; flood && i < 3000; i++) sb_circle(228, 228, 228, 0xffffff10);
  note("frames", frames);
}

void sb_event(i32 kind, i32 a, i32 b) {
  note("kind", kind); note("a", a); note("b", b);
  if (kind == SB_TIMER) note("timers", sb_load_i32("timers", 0) + 1);
  if (kind != SB_TAP) return;
  note("tap_x", a); note("tap_y", b);
  switch (a) {
    case 1: for (;;) __asm__ volatile(""); /* never returns */
    case 2: deep(0); break;
    case 3: sb_clear(0); break;                        /* drawing outside a frame */
    case 4: sb_log((const char *)0x7fffffff, 8); break; /* outside its memory */
    case 5: note("full", sb_kv_set("x", 1, big, 0x7fffffff)); break;
    case 6: sb_timer(20); break;
    case 7: sb_exit(); break;
    case 8: {
      i32 pages = 0;
      while (__builtin_wasm_memory_grow(0, 16) != (__SIZE_TYPE__)-1) pages += 16;
      note("pages", pages);
      break;
    }
    case 9: __builtin_trap();
    case 10: sb_redraw(); break;
    case 12: flood = 1; sb_redraw(); break;
    case 11: sb_vibrate(SB_TICK); note("steps", sb_steps()); break;
  }
}
