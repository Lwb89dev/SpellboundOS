/* Bounded diagnostic for the 32-bit stock Pixel Watch AudioReach library. */
#include <dlfcn.h>
#include <errno.h>
#include <math.h>
#include <pthread.h>
#include <signal.h>
#include <unistd.h>
#include <stdbool.h>
#include <string.h>
#include <stdarg.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>

/* Stock liblog normally sends these diagnostics to Android's logd. */
static int probe_min_prio(void)
{
    static int cached = -1;
    if (cached < 0) {
        const char *env = getenv("SPELLBOUND_LOG_MIN_PRIO");
        int v = env ? atoi(env) : 4;
        cached = (v >= 1 && v <= 7) ? v : 4;
    }
    return cached;
}

int __android_log_print(int priority, const char *tag, const char *format, ...)
{
    if (priority < probe_min_prio())
        return 0;
    fprintf(stderr, "%s: ", tag ? tag : "Android");
    va_list args;
    va_start(args, format);
    int result = vfprintf(stderr, format, args);
    va_end(args);
    fputc('\n', stderr);
    return result;
}

int __android_log_write(int priority, const char *tag, const char *message)
{
    return __android_log_print(priority, tag, "%s", message);
}

/* Public Audio Graph Manager API, aif_info. */
struct aif_info {
    char name[32];
    int32_t direction;
};

/* Public Audio Graph Manager API (audioreach-graphmgr agm_api.h). */
struct agm_media_config {
    uint32_t rate;
    uint32_t channels;
    uint32_t format;      /* enum agm_media_format: 2 = PCM_S16_LE */
    uint32_t data_format; /* 1 = fixed point */
};

struct agm_session_config {
    uint32_t dir;          /* 1 = RX */
    uint32_t sess_mode;    /* 0 = AGM_SESSION_DEFAULT */
    uint32_t start_threshold;
    uint32_t stop_threshold;
    uint8_t codec[32];     /* union agm_session_codec, unused for PCM */
    uint32_t data_mode;    /* 1 = AGM_DATA_BLOCKING */
    uint32_t sess_flags;
};

struct agm_buffer_config {
    uint32_t count;
    size_t size;
    size_t max_metadata_size;
};

/* Stock graph & calibration keys from vendor usecaseKvManager.xml, libar-pal.so, and cal.acdb. */
#define KEY_STREAMRX 0xA1000000u
#define PCM_DEEP_BUFFER 0xA1000001u
#define PCM_LL_PLAYBACK 0xA100000Eu
#define PCM_ULL_PLAYBACK 0xA1000011u
#define PCM_GENERIC_PLAYBACK 0xA1000014u
#define KEY_DEVICERX 0xA2000000u
#define SPEAKER 0xA2000001u
#define HANDSET 0xA2000004u /* present in IDP_acdb_cal_monaco_google.acdb; same mixer path, no SP */
#define KEY_VOLUME 0xA4000000u          /* PAL PayloadBuilder::populateStreamCkv (0..15) */
#define KEY_DEVICE_CHANNELS 0xA9000000u /* PAL PayloadBuilder::populateDevicePPCkv */
#define KEY_INSTANCE 0xAB000000u
#define KEY_DEVICEPP_RX 0xAC000000u
#define DEVICEPP_RX_AUDIO_MBDRC 0xAC000002u
#define DEVICEPP_RX_BYPASS 0xAC0000FEu
#define KEY_SPKR_PROT_MODE 0xBE000000u
#define KEY_SPKR_PROT_VI_MAP 0xBF000000u
#define KEY_STREAM_CHANNELS 0xD4000000u /* PAL PayloadBuilder::populateStreamCkv */
/* Capture keys, vendor usecaseKvManager.xml. */
#define KEY_STREAMTX 0xB1000000u
#define VOIP_TX_RECORD 0xB1000004u
#define RAW_RECORD 0xB1000009u
#define VOICE_RECOGNITION_RECORD 0xB1000011u
#define VOIP_RX_PLAYBACK 0xA1000005u
#define KEY_DEVICETX 0xA3000000u
/* The microphone is the MCU's and the MCU clocks the I2S bus. In the stock
 * calibration the TDM port of SPEAKER_MIC takes an external clock with one
 * channel; HANDSETMIC (0xA3000004) always drives its own, and the two clocks
 * on one bus give noise at full scale. */
#define SPEAKER_MIC 0xA3000001u
#define KEY_DEVICEPP_TX 0xAD000000u
#define DEVICEPP_TX_VOIP_FLUENCE_SMECNS 0xAD000007u
#define DEVICEPP_TX_VOICE_RECOGNITION 0xAD000017u
#define DEVICEPP_RX_VOIP_MBDRC 0xAC000003u

/* AGM metadata: num_gkv, gkv pairs, num_ckv, ckv pairs, prop_id, num_props. */
static uint32_t build_metadata_ckv(uint32_t *md,
                                   const uint32_t *gkv_pairs, uint32_t gkv_count,
                                   const uint32_t *ckv_pairs, uint32_t ckv_count)
{
    uint32_t n = 0;
    md[n++] = gkv_count;
    for (uint32_t i = 0; i < gkv_count * 2; ++i)
        md[n++] = gkv_pairs[i];
    md[n++] = ckv_count;
    for (uint32_t i = 0; i < ckv_count * 2; ++i)
        md[n++] = ckv_pairs[i];
    md[n++] = 0; /* no sub-graph property */
    md[n++] = 0;
    return n * sizeof(uint32_t);
}

#define LOAD(sym) do { sym = dlsym(agm, #sym); if (sym == NULL) { fprintf(stderr, "missing %s\n", #sym); return EXIT_FAILURE; } } while (0)

struct tone_variant {
    const char *name;
    uint32_t stream_kv;
    uint32_t instance;    /* 0 = omit KEY_INSTANCE */
    uint32_t devicepp_kv; /* 0 = omit DEVICEPP_RX */
    uint32_t ckv_flags;   /* bit0=VOL(0xA4), bit1=STREAM_CH(0xD4), bit2=DEV_CH(0xA9), bit3=SPKR_PROT(0xBE/0xBF) */
    uint32_t channels;
    uint32_t device_kv;   /* 0 = SPEAKER */
};

/* Plays a bounded 1 kHz tone on the stock speaker backend through AGM. */
static int play_tone(void *agm, uint32_t aif_id, double seconds, const struct tone_variant *var)
{
    int (*agm_aif_set_media_config)(uint32_t, struct agm_media_config *);
    int (*agm_aif_set_metadata)(uint32_t, uint32_t, uint8_t *);
    int (*agm_session_set_metadata)(uint32_t, uint32_t, uint8_t *);
    int (*agm_session_aif_set_metadata)(uint32_t, uint32_t, uint32_t, uint8_t *);
    int (*agm_session_aif_connect)(uint32_t, uint32_t, bool);
    int (*agm_session_open)(uint32_t, uint32_t, uint64_t *);
    int (*agm_session_set_config)(uint64_t, struct agm_session_config *, struct agm_media_config *, struct agm_buffer_config *);
    int (*agm_session_prepare)(uint64_t);
    int (*agm_session_start)(uint64_t);
    int (*agm_session_write)(uint64_t, void *, size_t *);
    int (*agm_session_stop)(uint64_t);
    int (*agm_session_close)(uint64_t);
    LOAD(agm_aif_set_media_config);
    LOAD(agm_aif_set_metadata);
    LOAD(agm_session_set_metadata);
    LOAD(agm_session_aif_set_metadata);
    LOAD(agm_session_aif_connect);
    LOAD(agm_session_open);
    LOAD(agm_session_set_config);
    LOAD(agm_session_prepare);
    LOAD(agm_session_start);
    LOAD(agm_session_write);
    LOAD(agm_session_stop);
    LOAD(agm_session_close);

    const uint32_t session = 100;
    const uint32_t ch = var->channels ? var->channels : 1;
    struct agm_media_config media = {48000, ch, 2, 1};
    uint32_t md[64];
    const uint32_t device_kv = var->device_kv ? var->device_kv : SPEAKER;
    printf("=== tone variant %s device=0x%x stream=0x%x inst=%u devicepp=0x%x ckv=0x%x ch=%u ===\n",
           var->name, device_kv, var->stream_kv, var->instance, var->devicepp_kv, var->ckv_flags, ch);
    int rc = agm_aif_set_media_config(aif_id, &media);
    printf("agm_aif_set_media_config=%d\n", rc);
    if (rc)
        return EXIT_FAILURE;

    const uint32_t device_gkv[] = {KEY_DEVICERX, device_kv};
    uint32_t device_ckv[8];
    uint32_t device_ckv_n = 0;
    if (var->ckv_flags & 0x4) {
        device_ckv[device_ckv_n * 2] = KEY_DEVICE_CHANNELS;
        device_ckv[device_ckv_n * 2 + 1] = ch;
        device_ckv_n++;
    }
    rc = agm_aif_set_metadata(aif_id,
                              build_metadata_ckv(md, device_gkv, 1,
                                                 device_ckv, device_ckv_n),
                              (uint8_t *)md);
    printf("agm_aif_set_metadata=%d\n", rc);

    uint32_t stream_gkv[4] = {KEY_STREAMRX, var->stream_kv, KEY_INSTANCE, var->instance};
    uint32_t stream_gkv_n = var->instance ? 2 : 1;
    uint32_t stream_ckv[8];
    uint32_t stream_ckv_n = 0;
    if (var->ckv_flags & 0x1) {
        stream_ckv[stream_ckv_n * 2] = KEY_VOLUME;
        /* PAL volume CKV: LEVEL_0 is full scale, LEVEL_15 the quietest step
         * (verified on the watch 2026-12-10: LEVEL_15 was inaudible on every
         * variant, LEVEL_0 plays through the speaker). */
        uint32_t level = 0;
        const char *lvl_env = getenv("SPELLBOUND_TONE_VOL_LEVEL");
        if (lvl_env != NULL && atoi(lvl_env) >= 0 && atoi(lvl_env) <= 15)
            level = (uint32_t)atoi(lvl_env);
        printf("stream volume CKV level=%u\n", level);
        stream_ckv[stream_ckv_n * 2 + 1] = level;
        stream_ckv_n++;
    }
    if (var->ckv_flags & 0x2) {
        stream_ckv[stream_ckv_n * 2] = KEY_STREAM_CHANNELS;
        stream_ckv[stream_ckv_n * 2 + 1] = ch;
        stream_ckv_n++;
    }
    rc = agm_session_set_metadata(session,
                                  build_metadata_ckv(md, stream_gkv, stream_gkv_n,
                                                     stream_ckv, stream_ckv_n),
                                  (uint8_t *)md);
    printf("agm_session_set_metadata=%d\n", rc);
    if (rc)
        return EXIT_FAILURE;

    if (var->devicepp_kv) {
        const uint32_t devicepp_gkv[] = {KEY_DEVICEPP_RX, var->devicepp_kv};
        uint32_t devicepp_ckv[8];
        uint32_t devicepp_ckv_n = 0;
        if (var->ckv_flags & 0x8) {
            devicepp_ckv[devicepp_ckv_n * 2] = KEY_SPKR_PROT_VI_MAP;
            devicepp_ckv[devicepp_ckv_n * 2 + 1] = 0; /* mono right */
            devicepp_ckv_n++;
            devicepp_ckv[devicepp_ckv_n * 2] = KEY_SPKR_PROT_MODE;
            devicepp_ckv[devicepp_ckv_n * 2 + 1] = 3; /* PAL default processing mode */
            devicepp_ckv_n++;
        }
        rc = agm_session_aif_set_metadata(session, aif_id,
                                          build_metadata_ckv(md, devicepp_gkv, 1,
                                                             devicepp_ckv, devicepp_ckv_n),
                                          (uint8_t *)md);
        printf("agm_session_aif_set_metadata=%d\n", rc);
        if (rc)
            return EXIT_FAILURE;
    } else {
        rc = agm_session_aif_set_metadata(session, aif_id,
                                          build_metadata_ckv(md, NULL, 0, NULL, 0),
                                          (uint8_t *)md);
        printf("agm_session_aif_set_metadata(empty)=%d\n", rc);
    }

    rc = agm_session_aif_connect(session, aif_id, true);
    printf("agm_session_aif_connect=%d\n", rc);
    if (rc)
        return EXIT_FAILURE;

    int result = EXIT_FAILURE;
    uint64_t handle = 0;
    rc = agm_session_open(session, 0, &handle);
    printf("agm_session_open=%d\n", rc);
    if (rc)
        goto disconnect;
    const size_t period = 960 * ch * sizeof(int16_t); /* 20 ms */
    struct agm_session_config config = {.dir = 1, .data_mode = 1};
    struct agm_buffer_config buffers = {.count = 4, .size = period};
    rc = agm_session_set_config(handle, &config, &media, &buffers);
    printf("agm_session_set_config=%d\n", rc);
    if (rc)
        goto close;
    rc = agm_session_prepare(handle);
    printf("agm_session_prepare=%d\n", rc);
    if (rc)
        goto close;
    rc = agm_session_start(handle);
    printf("agm_session_start=%d\n", rc);
    if (rc)
        goto close;
    int16_t pcm[960 * 2];
    double amp = 12000.0; /* -8.7 dBFS default */
    const char *amp_env = getenv("SPELLBOUND_TONE_AMP");
    if (amp_env != NULL && atoi(amp_env) > 0 && atoi(amp_env) <= 32000)
        amp = (double)atoi(amp_env);
    printf("tone amplitude=%.0f\n", amp);
    uint32_t frame = 0, periods = (uint32_t)(seconds * 50), written = 0;
    for (uint32_t p = 0; p < periods; ++p) {
        for (uint32_t i = 0; i < 960; ++i, ++frame) {
            int16_t s = (int16_t)(amp * sin(2.0 * M_PI * 1000.0 * frame / 48000.0));
            for (uint32_t c = 0; c < ch; ++c)
                pcm[i * ch + c] = s;
        }
        size_t count = period;
        rc = agm_session_write(handle, pcm, &count);
        if (rc) {
            printf("agm_session_write=%d after %u periods\n", rc, written);
            break;
        }
        ++written;
    }
    printf("tone periods written=%u of %u\n", written, periods);
    if (written == periods)
        result = EXIT_SUCCESS;
    printf("agm_session_stop=%d\n", agm_session_stop(handle));
close:
    printf("agm_session_close=%d\n", agm_session_close(handle));
disconnect:
    agm_session_aif_connect(session, aif_id, false);
    return result;
}



/* ---- Streaming: the microphone, and a call (speaker + microphone) ----
 *
 * stream mic  [rate]  microphone PCM (s16le mono) to stdout until stopped
 * stream call [rate]  stdin PCM to the speaker and microphone PCM to stdout
 *
 * SpellboundOS reads and writes the pipes; SIGTERM, a closed stdout or the
 * end of stdin stop the stream, and the graphs are always closed so the DSP
 * is left clean. Status lines go to stderr: "ready <dir> <variant>", then
 * "stopped". Graph keys come from vendor usecaseKvManager.xml; the microphone
 * is the MCU's (mixer "DMIC_MCU On", set by SpellboundOS before the start)
 * behind the TDM-LPAIF_RXTX-TX-PRIMARY backend, 48 kHz mono.
 */
struct agm_fns {
    int (*aif_set_media_config)(uint32_t, struct agm_media_config *);
    int (*aif_set_metadata)(uint32_t, uint32_t, uint8_t *);
    int (*session_set_metadata)(uint32_t, uint32_t, uint8_t *);
    int (*session_aif_set_metadata)(uint32_t, uint32_t, uint32_t, uint8_t *);
    int (*session_aif_connect)(uint32_t, uint32_t, bool);
    int (*session_open)(uint32_t, uint32_t, uint64_t *);
    int (*session_set_config)(uint64_t, struct agm_session_config *, struct agm_media_config *, struct agm_buffer_config *);
    int (*session_prepare)(uint64_t);
    int (*session_start)(uint64_t);
    int (*session_write)(uint64_t, void *, size_t *);
    int (*session_read)(uint64_t, void *, size_t *);
    int (*session_stop)(uint64_t);
    int (*session_close)(uint64_t);
    int (*session_set_ec_ref)(uint32_t, uint32_t, bool); /* optional */
};

static int load_fns(void *agm, struct agm_fns *f)
{
#define FN(field, sym) do { *(void **)&f->field = dlsym(agm, sym); if (f->field == NULL) { fprintf(stderr, "missing %s\n", sym); return -1; } } while (0)
    FN(aif_set_media_config, "agm_aif_set_media_config");
    FN(aif_set_metadata, "agm_aif_set_metadata");
    FN(session_set_metadata, "agm_session_set_metadata");
    FN(session_aif_set_metadata, "agm_session_aif_set_metadata");
    FN(session_aif_connect, "agm_session_aif_connect");
    FN(session_open, "agm_session_open");
    FN(session_set_config, "agm_session_set_config");
    FN(session_prepare, "agm_session_prepare");
    FN(session_start, "agm_session_start");
    FN(session_write, "agm_session_write");
    FN(session_read, "agm_session_read");
    FN(session_stop, "agm_session_stop");
    FN(session_close, "agm_session_close");
#undef FN
    *(void **)&f->session_set_ec_ref = dlsym(agm, "agm_session_set_ec_ref");
    return 0;
}

/* One graph to try: its stream, device and device-PP keys. */
struct graph_variant {
    const char *name;
    uint32_t stream_key, stream_kv, instance; /* instance 0 = omit */
    uint32_t device_key, device_kv;
    uint32_t devicepp_key, devicepp_kv;       /* 0 = empty device-PP metadata */
    bool volume_ckv;                          /* stream volume CKV LEVEL_0 (playback) */
    bool ec_ref;                              /* capture: echo reference from the speaker */
};

struct open_stream {
    uint32_t session, aif;
    uint64_t handle;
    bool connected, open, started;
};

static void close_stream(const struct agm_fns *f, struct open_stream *st)
{
    if (st->started)
        f->session_stop(st->handle);
    if (st->open)
        f->session_close(st->handle);
    if (st->connected)
        f->session_aif_connect(st->session, st->aif, false);
    st->started = st->open = st->connected = false;
}

static int open_graph(const struct agm_fns *f, struct open_stream *st, uint32_t dir,
                      uint32_t rate, const struct graph_variant *v, uint32_t ec_aif,
                      uint32_t backend_rate)
{
    uint32_t md[64];
    struct agm_media_config backend = {backend_rate, 1, 2, 1};
    struct agm_media_config media = {rate, 1, 2, 1};
    int rc = f->aif_set_media_config(st->aif, &backend);
    if (rc) {
        fprintf(stderr, "%s: aif media config=%d\n", v->name, rc);
        return rc;
    }
    const uint32_t dev_gkv[] = {v->device_key, v->device_kv};
    rc = f->aif_set_metadata(st->aif, build_metadata_ckv(md, dev_gkv, 1, NULL, 0), (uint8_t *)md);
    if (rc) {
        fprintf(stderr, "%s: aif metadata=%d\n", v->name, rc);
        return rc;
    }
    uint32_t stream_gkv[4] = {v->stream_key, v->stream_kv, KEY_INSTANCE, v->instance};
    uint32_t stream_ckv[2] = {KEY_VOLUME, 0};
    rc = f->session_set_metadata(st->session,
                                 build_metadata_ckv(md, stream_gkv, v->instance ? 2 : 1,
                                                    stream_ckv, v->volume_ckv ? 1 : 0),
                                 (uint8_t *)md);
    if (rc) {
        fprintf(stderr, "%s: session metadata=%d\n", v->name, rc);
        return rc;
    }
    /* Capture repeats the device next to its post-processing, as the stock
     * usecaseKvManager.xml does: the echo reference graph is looked up with
     * these keys and without the capture device's own. */
    const uint32_t pp_gkv[] = {v->devicepp_key, v->devicepp_kv, v->device_key, v->device_kv};
    rc = f->session_aif_set_metadata(st->session, st->aif,
                                     build_metadata_ckv(md, pp_gkv, !v->devicepp_kv ? 0 : dir == 1 ? 1 : 2, NULL, 0),
                                     (uint8_t *)md);
    if (rc) {
        fprintf(stderr, "%s: session-aif metadata=%d\n", v->name, rc);
        return rc;
    }
    rc = f->session_aif_connect(st->session, st->aif, true);
    if (rc) {
        fprintf(stderr, "%s: connect=%d\n", v->name, rc);
        return rc;
    }
    st->connected = true;
    if (v->ec_ref && f->session_set_ec_ref != NULL) {
        int ec = f->session_set_ec_ref(st->session, ec_aif, true);
        fprintf(stderr, "%s: echo reference=%d\n", v->name, ec);
    }
    rc = f->session_open(st->session, 0, &st->handle);
    if (rc) {
        fprintf(stderr, "%s: open=%d\n", v->name, rc);
        close_stream(f, st);
        return rc;
    }
    st->open = true;
    struct agm_session_config config = {.dir = dir, .data_mode = 1};
    struct agm_buffer_config buffers = {.count = 4, .size = (rate / 50) * sizeof(int16_t)};
    rc = f->session_set_config(st->handle, &config, &media, &buffers);
    if (rc == 0)
        rc = f->session_prepare(st->handle);
    if (rc == 0)
        rc = f->session_start(st->handle);
    if (rc) {
        fprintf(stderr, "%s: start=%d\n", v->name, rc);
        close_stream(f, st);
        return rc;
    }
    st->started = true;
    return 0;
}

static int open_first(const struct agm_fns *f, struct open_stream *st, uint32_t dir, uint32_t rate,
                      const struct graph_variant *vars, size_t n, uint32_t ec_aif)
{
    const char *only = getenv(dir == 1 ? "SPELLBOUND_RX_VARIANT" : "SPELLBOUND_TX_VARIANT");
    /* The speaker backend runs at 48 kHz. The MCU microphone's TDM backend
     * is untested: the stock VA mic profile on the same backend says
     * 16 kHz, so capture tries 48 kHz first and then 16 kHz (the graph
     * converts to the stream rate). */
    static const uint32_t rx_rates[] = {48000};
    static const uint32_t tx_rates[] = {48000, 16000};
    const uint32_t *rates = dir == 1 ? rx_rates : tx_rates;
    size_t nrates = dir == 1 ? 1 : 2;
    for (size_t r = 0; r < nrates; ++r) {
        for (size_t i = 0; i < n; ++i) {
            if (only != NULL && atoi(only) != (int)i)
                continue;
            fprintf(stderr, "trying %s %s backend %u Hz\n", dir == 1 ? "rx" : "tx", vars[i].name, rates[r]);
            if (open_graph(f, st, dir, rate, &vars[i], ec_aif, rates[r]) == 0) {
                fprintf(stderr, "ready %s %zu %s@%u\n", dir == 1 ? "rx" : "tx", i, vars[i].name, rates[r]);
                return 0;
            }
        }
    }
    return -1;
}

static volatile sig_atomic_t stream_stop;

static void on_stop(int sig)
{
    (void)sig;
    stream_stop = 1;
}

/* Writes all of buf, or fails: a closed pipe ends the stream. */
static bool write_all(int fd, const void *buf, size_t len)
{
    const uint8_t *p = buf;
    while (len > 0) {
        ssize_t n = write(fd, p, len);
        if (n < 0 && errno == EINTR && !stream_stop)
            continue;
        if (n <= 0)
            return false;
        p += n;
        len -= (size_t)n;
    }
    return true;
}

static bool read_all(int fd, void *buf, size_t len)
{
    uint8_t *p = buf;
    while (len > 0) {
        ssize_t n = read(fd, p, len);
        if (n < 0 && errno == EINTR && !stream_stop)
            continue;
        if (n <= 0)
            return false;
        p += n;
        len -= (size_t)n;
    }
    return true;
}

struct capture_ctx {
    const struct agm_fns *f;
    struct open_stream *st;
    size_t period;
};

static void *capture_loop(void *arg)
{
    struct capture_ctx *c = arg;
    uint8_t buf[48000 / 50 * 2];
    while (!stream_stop) {
        size_t count = c->period;
        if (c->f->session_read(c->st->handle, buf, &count) != 0 || count == 0) {
            fprintf(stderr, "capture read failed\n");
            break;
        }
        if (!write_all(STDOUT_FILENO, buf, count))
            break;
    }
    stream_stop = 1;
    return NULL;
}

static int run_stream(void *agm, const struct aif_info *ifs, size_t nifs, bool call, uint32_t rate)
{
    struct agm_fns f;
    if (load_fns(agm, &f) != 0)
        return EXIT_FAILURE;
    if (rate != 8000 && rate != 16000 && rate != 48000) {
        fprintf(stderr, "rate must be 8000, 16000 or 48000\n");
        return EXIT_FAILURE;
    }
    int rx_aif = -1, tx_aif = -1;
    for (size_t i = 0; i < nifs; ++i) {
        if (strncmp(ifs[i].name, "CODEC_DMA-LPAIF_RXTX-RX-0", sizeof(ifs[i].name)) == 0)
            rx_aif = (int)i;
        if (strncmp(ifs[i].name, "TDM-LPAIF_RXTX-TX-PRIMARY", sizeof(ifs[i].name)) == 0)
            tx_aif = (int)i;
    }
    if (tx_aif < 0 || (call && rx_aif < 0)) {
        fprintf(stderr, "backend missing: rx=%d tx=%d\n", rx_aif, tx_aif);
        return EXIT_FAILURE;
    }
    struct sigaction sa = {0};
    sa.sa_handler = on_stop;
    sigaction(SIGTERM, &sa, NULL);
    sigaction(SIGINT, &sa, NULL);
    signal(SIGPIPE, SIG_IGN);

    /* Playback first: the known-audible tone graph (variant "LL-bypass-vol"),
     * then the VoIP graph. */
    static const struct graph_variant rx_vars[] = {
        {"LL-bypass", KEY_STREAMRX, PCM_LL_PLAYBACK, 1, KEY_DEVICERX, SPEAKER, KEY_DEVICEPP_RX, DEVICEPP_RX_BYPASS, true, false},
        {"VOIP-RX", KEY_STREAMRX, VOIP_RX_PLAYBACK, 0, KEY_DEVICERX, SPEAKER, KEY_DEVICEPP_RX, DEVICEPP_RX_VOIP_MBDRC, true, false},
    };
    /* A call wants echo cancellation; dictation wants the recognition graph. */
    static const struct graph_variant call_tx[] = {
        {"VOIP-TX-ECNS", KEY_STREAMTX, VOIP_TX_RECORD, 0, KEY_DEVICETX, SPEAKER_MIC, KEY_DEVICEPP_TX, DEVICEPP_TX_VOIP_FLUENCE_SMECNS, false, true},
        {"RAW", KEY_STREAMTX, RAW_RECORD, 0, KEY_DEVICETX, SPEAKER_MIC, 0, 0, false, false},
    };
    static const struct graph_variant mic_tx[] = {
        {"VOICE-REC", KEY_STREAMTX, VOICE_RECOGNITION_RECORD, 1, KEY_DEVICETX, SPEAKER_MIC, KEY_DEVICEPP_TX, DEVICEPP_TX_VOICE_RECOGNITION, false, false},
        {"RAW", KEY_STREAMTX, RAW_RECORD, 0, KEY_DEVICETX, SPEAKER_MIC, 0, 0, false, false},
        {"VOIP-TX", KEY_STREAMTX, VOIP_TX_RECORD, 0, KEY_DEVICETX, SPEAKER_MIC, KEY_DEVICEPP_TX, DEVICEPP_TX_VOIP_FLUENCE_SMECNS, false, false},
    };
    struct open_stream rx = {.session = 100, .aif = (uint32_t)rx_aif};
    struct open_stream tx = {.session = 101, .aif = (uint32_t)tx_aif};
    int result = EXIT_FAILURE;
    if (call && open_first(&f, &rx, 1, rate, rx_vars, sizeof(rx_vars) / sizeof(rx_vars[0]), 0) != 0) {
        fprintf(stderr, "no playback graph opened\n");
        goto out;
    }
    if (open_first(&f, &tx, 0, rate, call ? call_tx : mic_tx,
                   call ? sizeof(call_tx) / sizeof(call_tx[0]) : sizeof(mic_tx) / sizeof(mic_tx[0]),
                   (uint32_t)rx_aif) != 0) {
        fprintf(stderr, "no capture graph opened\n");
        goto out;
    }
    size_t period = (rate / 50) * sizeof(int16_t); /* 20 ms */
    struct capture_ctx cctx = {&f, &tx, period};
    pthread_t capture;
    if (pthread_create(&capture, NULL, capture_loop, &cctx) != 0)
        goto out;
    if (call) {
        uint8_t buf[48000 / 50 * 2];
        while (!stream_stop) {
            if (!read_all(STDIN_FILENO, buf, period))
                break;
            size_t count = period;
            if (f.session_write(rx.handle, buf, &count) != 0) {
                fprintf(stderr, "playback write failed\n");
                break;
            }
        }
    } else {
        /* The microphone alone: stdin closing (SpellboundOS going away) stops it. */
        uint8_t b;
        while (!stream_stop && read(STDIN_FILENO, &b, 1) > 0)
            ;
    }
    stream_stop = 1;
    /* Stop the capture session first so a blocking read returns. */
    close_stream(&f, &tx);
    pthread_join(capture, NULL);
    result = EXIT_SUCCESS;
out:
    close_stream(&f, &tx);
    close_stream(&f, &rx);
    fprintf(stderr, "stopped\n");
    return result;
}

int main(int argc, char **argv)
{
    bool tone = argc > 1 && strcmp(argv[1], "tone") == 0;
    bool stream = argc > 2 && strcmp(argv[1], "stream") == 0 &&
                  (strcmp(argv[2], "mic") == 0 || strcmp(argv[2], "call") == 0);
    int only_variant = (!stream && argc > 2) ? atoi(argv[2]) : -1;
    /* In a stream stdout carries PCM: every message goes to stderr. */
    if (!stream)
        setvbuf(stdout, NULL, _IONBF, 0);
    FILE *say = stream ? stderr : stdout;
    void *agm = dlopen("libagm.so", RTLD_NOW);
    if (agm == NULL) {
        fprintf(stderr, "load libagm: %s\n", dlerror());
        return EXIT_FAILURE;
    }

    int (*init)(void) = dlsym(agm, "agm_init");
    void (*deinit)(void) = dlsym(agm, "agm_deinit");
    int (*get_interfaces)(struct aif_info *, size_t *) = dlsym(agm, "agm_get_aif_info_list");
    if (init == NULL || deinit == NULL || get_interfaces == NULL) {
        fputs("stock libagm is missing the initialization or interface API\n", stderr);
        dlclose(agm);
        return EXIT_FAILURE;
    }
    fputs("stock libagm loaded\n", say);

    int result = init();
    fprintf(say, "agm_init=%d\n", result);
    if (result != 0) {
        dlclose(agm);
        return EXIT_FAILURE;
    }

    struct aif_info interfaces[128] = {0};
    size_t count = 0;
    result = get_interfaces(NULL, &count);
    fprintf(say, "agm_get_aif_info_list=%d interfaces=%zu\n", result, count);
    if (result == 0 && count > 0 && count <= sizeof(interfaces) / sizeof(interfaces[0])) {
        result = get_interfaces(interfaces, &count);
        for (size_t i = 0; result == 0 && i < count && i < sizeof(interfaces) / sizeof(interfaces[0]); ++i) {
            fprintf(say, "  %zu %.*s dir=%d\n", i, (int)sizeof(interfaces[i].name), interfaces[i].name, interfaces[i].direction);
        }
    }
    if (stream && result == 0) {
        uint32_t rate = argc > 3 ? (uint32_t)atoi(argv[3]) : 48000;
        int status = run_stream(agm, interfaces, count, strcmp(argv[2], "call") == 0, rate);
        deinit();
        dlclose(agm);
        return status;
    }
    if (tone && result == 0) {
        /* Speaker backend from vendor resourcemanager_monaco_idp_google.xml. */
        int status = EXIT_FAILURE;
        for (size_t i = 0; i < count && i < sizeof(interfaces) / sizeof(interfaces[0]); ++i) {
            if (strncmp(interfaces[i].name, "CODEC_DMA-LPAIF_RXTX-RX-0", sizeof(interfaces[i].name)) == 0) {
                /* Exact PAL PayloadBuilder CKVs: 0xA4=VOLUME(level, default 0), 0xD4=STREAM_CH, 0xA9=DEV_CH, 0xBE/0xBF=SPKR_PROT. */
                static const struct tone_variant variants[] = {
                    {"ULL-2key-vol",       PCM_ULL_PLAYBACK,     0, 0,                      0x1, 1},
                    {"ULL-2key-vol-ch1",   PCM_ULL_PLAYBACK,     0, 0,                      0x7, 1},
                    {"LL-bypass-vol",      PCM_LL_PLAYBACK,      1, DEVICEPP_RX_BYPASS,     0x1, 1},
                    {"LL-bypass-vol-ch1",  PCM_LL_PLAYBACK,      1, DEVICEPP_RX_BYPASS,     0x7, 1},
                    {"DEEP_BUF-MBDRC-pal",   PCM_DEEP_BUFFER,      1, DEVICEPP_RX_AUDIO_MBDRC, 0xf, 1},
                    {"LL-MBDRC-pal",         PCM_LL_PLAYBACK,      1, DEVICEPP_RX_AUDIO_MBDRC, 0xf, 1},
                    {"GENERIC-MBDRC-pal",    PCM_GENERIC_PLAYBACK, 0, DEVICEPP_RX_AUDIO_MBDRC, 0xf, 1},
                    /* Handset: same backend and mixer path, graph without speaker protection. */
                    {"HANDSET-LL-bypass",    PCM_LL_PLAYBACK,      1, DEVICEPP_RX_BYPASS,     0x1, 1, HANDSET},
                    {"HANDSET-LL-MBDRC",     PCM_LL_PLAYBACK,      1, DEVICEPP_RX_AUDIO_MBDRC, 0x7, 1, HANDSET},
                    {"HANDSET-DEEP-MBDRC",   PCM_DEEP_BUFFER,      1, DEVICEPP_RX_AUDIO_MBDRC, 0x7, 1, HANDSET},
                };
                size_t nvars = sizeof(variants) / sizeof(variants[0]);
                for (size_t v = 0; v < nvars && status != EXIT_SUCCESS; ++v) {
                    if (only_variant >= 0 && (int)v != only_variant)
                        continue;
                    double secs = 2.5;
                    const char *secs_env = getenv("SPELLBOUND_TONE_SECONDS");
                    if (secs_env != NULL && atoi(secs_env) >= 1 && atoi(secs_env) <= 10)
                        secs = (double)atoi(secs_env);
                    status = play_tone(agm, (uint32_t)i, secs, &variants[v]);
                }
                break;
            }
        }
        deinit();
        dlclose(agm);
        return status;
    }
    deinit();
    dlclose(agm);
    return result == 0 && count > 0 && count <= sizeof(interfaces) / sizeof(interfaces[0])
               ? EXIT_SUCCESS : EXIT_FAILURE;
}
