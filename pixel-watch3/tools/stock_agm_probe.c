/* Bounded diagnostic for the 32-bit stock Pixel Watch AudioReach library. */
#include <dlfcn.h>
#include <math.h>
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

/* Public Audio Graph Manager API, aif_info. */
struct aif_info {
    char name[32];
    int32_t direction;
};

int main(int argc, char **argv)
{
    bool tone = argc > 1 && strcmp(argv[1], "tone") == 0;
    int only_variant = (argc > 2) ? atoi(argv[2]) : -1;
    setvbuf(stdout, NULL, _IONBF, 0);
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
    puts("stock libagm loaded");

    int result = init();
    printf("agm_init=%d\n", result);
    if (result != 0) {
        dlclose(agm);
        return EXIT_FAILURE;
    }

    struct aif_info interfaces[128] = {0};
    size_t count = 0;
    result = get_interfaces(NULL, &count);
    printf("agm_get_aif_info_list=%d interfaces=%zu\n", result, count);
    if (result == 0 && count > 0 && count <= sizeof(interfaces) / sizeof(interfaces[0])) {
        result = get_interfaces(interfaces, &count);
        for (size_t i = 0; result == 0 && i < count && i < sizeof(interfaces) / sizeof(interfaces[0]); ++i) {
            printf("  %zu %.*s dir=%d\n", i, (int)sizeof(interfaces[i].name), interfaces[i].name, interfaces[i].direction);
        }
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
