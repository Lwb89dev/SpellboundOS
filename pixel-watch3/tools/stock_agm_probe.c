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
int __android_log_print(int priority, const char *tag, const char *format, ...)
{
    if (priority < 4)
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

/* Stock graph keys from vendor usecaseKvManager.xml. */
#define KEY_STREAMRX 0xA1000000u
#define PCM_DEEP_BUFFER 0xA1000001u
#define PCM_LL_PLAYBACK 0xA100000Eu
#define KEY_DEVICERX 0xA2000000u
#define SPEAKER 0xA2000001u
#define KEY_INSTANCE 0xAB000000u
#define KEY_DEVICEPP_RX 0xAC000000u
#define DEVICEPP_RX_AUDIO_MBDRC 0xAC000002u

/* AGM metadata: num_gkv, gkv pairs, num_ckv, ckv pairs, prop_id, num_props. */
static uint32_t build_metadata(uint32_t *md, const uint32_t *pairs, uint32_t count)
{
    uint32_t n = 0;
    md[n++] = count;
    for (uint32_t i = 0; i < count * 2; ++i)
        md[n++] = pairs[i];
    md[n++] = 0; /* no CKVs */
    md[n++] = 0; /* no sub-graph property */
    md[n++] = 0;
    return n * sizeof(uint32_t);
}

#define LOAD(sym) do { sym = dlsym(agm, #sym); if (sym == NULL) { fprintf(stderr, "missing %s\n", #sym); return EXIT_FAILURE; } } while (0)

/* Plays a bounded 1 kHz tone on the stock speaker backend through AGM. */
static int play_tone(void *agm, uint32_t aif_id, double seconds, uint32_t stream_kv, uint32_t devicepp_kv)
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
    struct agm_media_config media = {48000, 1, 2, 1};
    uint32_t md[32];
    int rc = agm_aif_set_media_config(aif_id, &media);
    printf("agm_aif_set_media_config=%d\n", rc);
    if (rc)
        return EXIT_FAILURE;
    const uint32_t device[] = {KEY_DEVICERX, SPEAKER};
    rc = agm_aif_set_metadata(aif_id, build_metadata(md, device, 1), (uint8_t *)md);
    printf("agm_aif_set_metadata=%d\n", rc);
    printf("tone graph stream=0x%x devicepp=0x%x\n", stream_kv, devicepp_kv);
    const uint32_t stream[] = {KEY_STREAMRX, stream_kv, KEY_INSTANCE, 1};
    rc = agm_session_set_metadata(session, build_metadata(md, stream, 2), (uint8_t *)md);
    printf("agm_session_set_metadata=%d\n", rc);
    if (rc)
        return EXIT_FAILURE;
    const uint32_t devicepp[] = {KEY_DEVICERX, SPEAKER, KEY_DEVICEPP_RX, devicepp_kv};
    rc = agm_session_aif_set_metadata(session, aif_id, build_metadata(md, devicepp, devicepp_kv ? 2 : 1), (uint8_t *)md);
    printf("agm_session_aif_set_metadata=%d\n", rc);
    if (rc)
        return EXIT_FAILURE;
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
    const size_t period = 960 * sizeof(int16_t); /* 20 ms */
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
    int16_t pcm[960];
    uint32_t frame = 0, periods = (uint32_t)(seconds * 50), written = 0;
    for (uint32_t p = 0; p < periods; ++p) {
        for (int i = 0; i < 960; ++i, ++frame)
            pcm[i] = (int16_t)(9000.0 * sin(2.0 * M_PI * 1000.0 * frame / 48000.0));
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
                /* Stock PAL graphs first, then reduced key sets. */
                static const uint32_t variants[][2] = {
                    {PCM_DEEP_BUFFER, DEVICEPP_RX_AUDIO_MBDRC},
                    {PCM_LL_PLAYBACK, DEVICEPP_RX_AUDIO_MBDRC},
                    {PCM_DEEP_BUFFER, 0},
                    {PCM_LL_PLAYBACK, 0},
                };
                for (size_t v = 0; v < sizeof(variants) / sizeof(variants[0]) && status != EXIT_SUCCESS; ++v)
                    status = play_tone(agm, (uint32_t)i, 3.0, variants[v][0], variants[v][1]);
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
