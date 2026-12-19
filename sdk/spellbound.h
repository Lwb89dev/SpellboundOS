/* SpellboundOS app SDK, API level 1 — one header, no library.
 *
 * Build with a stock LLVM (clang and wasm-ld):
 *
 *   clang --target=wasm32 -Os -flto -nostdlib -ffreestanding -Wall -Wextra \
 *     -Wl,--no-entry -Wl,--strip-all -Wl,-z,stack-size=16384 \
 *     -I path/to/sdk -o app.wasm app.c
 *
 * Any language that compiles to WebAssembly can call the same imports: this
 * file is the reference of their names and types. The module may import only
 * from "spellbound" (no WASI) and must export its memory as "memory".
 */
#ifndef SPELLBOUND_H
#define SPELLBOUND_H

typedef signed int i32;
typedef unsigned int u32;
typedef signed long long i64;
typedef unsigned long long u64;
typedef unsigned char u8;

#define SB_IMPORT(name) __attribute__((import_module("spellbound"), import_name(name)))
#define SB_EXPORT(name) __attribute__((export_name(name), used))

/* ---- what your app defines ------------------------------------------------ */

/* Once, before anything else. Load your saved state here. Optional. */
SB_EXPORT("sb_start") void sb_start(void);
/* Draw the whole screen. Called after sb_redraw(), never by itself. */
SB_EXPORT("sb_frame") void sb_frame(void);
/* Something happened: see the SB_* events. Optional. */
SB_EXPORT("sb_event") void sb_event(i32 kind, i32 a, i32 b);

enum {
  SB_TAP = 1,        /* a, b: where */
  SB_LONG_PRESS = 2, /* a, b: where */
  SB_DRAG = 3,       /* a, b: movement since the last one */
  SB_DRAG_END = 4,   /* a, b: speed, units per second */
  SB_CROWN = 5,      /* a: units scrolled, positive = further down a list */
  SB_TIMER = 6,      /* the timer of sb_timer() */
  SB_PAUSE = 7,      /* the screen goes dark, or the app closes: save now */
  SB_RESUME = 8,     /* the screen is on again; a redraw follows by itself */
  SB_WORKOUT_UPDATE = 9 /* API 2 ("workout_link"): live workout stats updated from phone */
};

/* ---- drawing: only inside sb_frame() --------------------------------------
 * The screen is a disc in a 456 x 456 square, centre (228, 228), on every
 * model: the watch scales it. Colours are 0xRRGGBBAA. Limits for one frame:
 * 4000 commands, 16 times the area of the screen, no coordinate over 2000. */

#define SB_SIZE 456
#define SB_MID 228.0f
#define SB_RGBA(r, g, b, a) ((u32)(r) << 24 | (u32)(g) << 16 | (u32)(b) << 8 | (u32)(a))

SB_IMPORT("clear") void sb_clear(u32 rgba);
SB_IMPORT("rect") void sb_rect(float x, float y, float w, float h, float radius, u32 rgba);
SB_IMPORT("circle") void sb_circle(float cx, float cy, float r, u32 rgba);
/* from, to: degrees clockwise from 12 o'clock; r is the outer radius. */
SB_IMPORT("ring") void sb_ring(float cx, float cy, float r, float thick, float from, float to, u32 rgba);
SB_IMPORT("line") void sb_line(float x0, float y0, float x1, float y1, float width, u32 rgba);

enum {
  SB_REGULAR = 0, SB_MEDIUM = 1, SB_SEMIBOLD = 2, SB_BOLD = 3,
  SB_LEFT = 0, SB_CENTER = 4, SB_RIGHT = 8, /* what x means */
  SB_TABULAR = 16                           /* digits of equal width */
};
/* One line of UTF-8 text; y is the middle of the capital letters. size 8-200. */
SB_IMPORT("text") void sb_text(float x, float y, const char *s, u32 len, i32 size, i32 style, u32 rgba);
SB_IMPORT("text_width") float sb_text_width(const char *s, u32 len, i32 size, i32 style);
/* w x h pixels, 4 bytes each (R, G, B, A), top-left corner at x, y. */
SB_IMPORT("image") void sb_image(float x, float y, const u8 *rgba, u32 w, u32 h);

/* ---- life of the app ------------------------------------------------------ */

SB_IMPORT("redraw") void sb_redraw(void);  /* ask for one sb_frame(), 30 a second at most */
SB_IMPORT("timer") void sb_timer(i32 ms);  /* one SB_TIMER after ms (16 or more); 0 cancels it */
SB_IMPORT("exit") void sb_exit(void);      /* leave the app */

/* ---- the watch ------------------------------------------------------------ */

SB_IMPORT("now") i64 sb_now(void);               /* Unix time, ms */
SB_IMPORT("uptime") i64 sb_uptime(void);         /* ms since the app started; never jumps */
SB_IMPORT("utc_offset") i32 sb_utc_offset(void); /* minutes to add for local time */
SB_IMPORT("lang") i32 sb_lang(void);             /* SB_LANG('i','t') ... */
#define SB_LANG(a, b) ((i32)(a) << 8 | (i32)(b))
SB_IMPORT("accent") u32 sb_accent(void);         /* the colour the wearer chose */
SB_IMPORT("battery") i32 sb_battery(void);       /* percent, -1 unknown */
SB_IMPORT("random") void sb_random(void *p, u32 len);
SB_IMPORT("log") void sb_log(const char *s, u32 len); /* to the system log; for development */

/* Permission "vibrate" */
enum { SB_TICK = 0, SB_LEFT_CUE = 1, SB_RIGHT_CUE = 2, SB_DONE = 3 };
SB_IMPORT("vibrate") void sb_vibrate(i32 kind);
/* Permission "stay_lit": the screen stays on for this many seconds from now (60
 * at most: call it again while it matters). The watch stops listening half an
 * hour after the last touch. Without it the screen goes dark as usual. */
SB_IMPORT("stay_lit") void sb_stay_lit(i32 seconds);
/* Permission "steps": steps today, -1 unknown */
SB_IMPORT("steps") i32 sb_steps(void);
/* Permission "heart_rate": the last valid measurement, -1 none */
SB_IMPORT("heart_rate") i32 sb_heart_rate(void);

/* ---- API level 2: live phone workout telemetry (permission "workout_link") - */
enum {
  SB_WK_ACTIVE   = 1 << 0, /* workout active (running or paused) */
  SB_WK_PAUSED   = 1 << 1, /* workout paused */
  SB_WK_IMPERIAL = 1 << 2, /* 1 = mi / mph, 0 = km / km/h */
  SB_WK_RUNSTR   = 1 << 3, /* 1 = RUNSTR source, 0 = Kratos source */
  SB_WK_HAS_HR   = 1 << 4  /* 1 = hr_bpm field is populated by phone */
};

enum {
  SB_SPORT_UNKNOWN    = 0,
  SB_SPORT_RUNNING    = 1,
  SB_SPORT_MARATHON   = 2,
  SB_SPORT_TRAIL      = 3,
  SB_SPORT_CYCLING    = 4,
  SB_SPORT_GRAVEL     = 5,
  SB_SPORT_MTB        = 6,
  SB_SPORT_HIKING     = 7,
  SB_SPORT_WALKING    = 8,
  SB_SPORT_NORDIC_SKI = 9,
  SB_SPORT_SKIALP     = 10
};

enum {
  SB_WK_CMD_PAUSE  = 1,
  SB_WK_CMD_RESUME = 2,
  SB_WK_CMD_LAP    = 3,
  SB_WK_CMD_STOP   = 4
};

typedef struct {
  u32 flags;          /* SB_WK_* bitmask */
  u32 sport;          /* SB_SPORT_* */
  u32 duration_sec;   /* elapsed active seconds */
  u32 distance_m;     /* distance in meters */
  u32 avg_speed_x100; /* average speed in km/h * 100 */
  u32 cur_speed_x100; /* current speed in km/h * 100 */
  u32 calories_kcal;  /* calories burned (kcal) */
  u32 elev_gain_m;    /* elevation gain D+ in meters */
  u32 pace_sec_km;    /* average pace in seconds per km (0 = unknown) */
  u32 hr_bpm;         /* phone heart rate bpm (0 = unknown) */
} sb_workout_t;

/* Returns 1 = active/fresh workout stats, 0 = connected/idle, -1 = disconnected/stale. */
SB_IMPORT("workout_stats") i32 sb_workout_stats(sb_workout_t *out, u32 cap);
/* Sends SB_WK_CMD_* to the active phone workout app. Returns 1 if sent. */
SB_IMPORT("workout_cmd") i32 sb_workout_cmd(i32 cmd);

/* ---- private storage: 256 KiB, keys up to 64 bytes ------------------------- */

/* The value's length, or -1. Nothing is written when it is larger than cap. */
SB_IMPORT("kv_get") i32 sb_kv_get(const char *key, u32 klen, void *value, u32 cap);
SB_IMPORT("kv_set") i32 sb_kv_set(const char *key, u32 klen, const void *value, u32 len); /* 1 = kept */
SB_IMPORT("kv_del") void sb_kv_del(const char *key, u32 klen);

/* ---- small helpers -------------------------------------------------------- */

static inline u32 sb_strlen(const char *s) { u32 n = 0; while (s[n]) n++; return n; }
static inline void sb_puts(float x, float y, const char *s, i32 size, i32 style, u32 rgba) {
  sb_text(x, y, s, sb_strlen(s), size, style, rgba);
}
/* Writes v in decimal at p (12 bytes are enough) and returns its length. */
static inline u32 sb_itoa(char *p, i32 v) {
  char t[12]; u32 n = 0, len = 0; u32 u = v < 0 ? 0u - (u32)v : (u32)v;
  do { t[n++] = (char)('0' + u % 10); u /= 10; } while (u);
  if (v < 0) p[len++] = '-';
  while (n) p[len++] = t[--n];
  p[len] = 0;
  return len;
}
static inline i32 sb_load_i32(const char *key, i32 otherwise) {
  i32 v; return sb_kv_get(key, sb_strlen(key), &v, sizeof v) == sizeof v ? v : otherwise;
}
static inline i32 sb_save_i32(const char *key, i32 v) { return sb_kv_set(key, sb_strlen(key), &v, sizeof v); }

/* clang may turn loops into calls to these two; WebAssembly does them itself. */
__attribute__((weak)) void *memset(void *d, int c, __SIZE_TYPE__ n) { u8 *p = d; while (n--) *p++ = (u8)c; return d; }
__attribute__((weak)) void *memcpy(void *d, const void *s, __SIZE_TYPE__ n) {
  u8 *p = d; const u8 *q = s; while (n--) *p++ = *q++; return d;
}

#endif
