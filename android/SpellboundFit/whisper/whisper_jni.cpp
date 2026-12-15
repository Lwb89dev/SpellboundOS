// JNI for dev.spellboundfit.service.WhisperEngine: load a model, turn 16 kHz
// speech into text, free the model. Calls are serialised by the Java side.
#include <asm/hwcap.h>
#include <jni.h>
#include <sys/auxv.h>

#include <algorithm>
#include <string>
#include <vector>

#include "whisper.h"

namespace {

constexpr int kRate = WHISPER_SAMPLE_RATE;

void quiet(enum ggml_log_level, const char *, void *) {}

}  // namespace

extern "C" JNIEXPORT jboolean JNICALL
Java_dev_spellboundfit_service_WhisperEngine_nativeSupported(JNIEnv *, jclass) {
    const unsigned long cap = getauxval(AT_HWCAP);
    return (cap & HWCAP_ASIMDDP) != 0 && (cap & HWCAP_ASIMDHP) != 0;
}

extern "C" JNIEXPORT jlong JNICALL
Java_dev_spellboundfit_service_WhisperEngine_nativeLoad(JNIEnv *env, jclass, jstring path) {
    whisper_log_set(quiet, nullptr);
    const char *p = env->GetStringUTFChars(path, nullptr);
    if (p == nullptr) return 0;
    whisper_context_params params = whisper_context_default_params();
    params.use_gpu = false;
    whisper_context *ctx = whisper_init_from_file_with_params(p, params);
    env->ReleaseStringUTFChars(path, p);
    return reinterpret_cast<jlong>(ctx);
}

extern "C" JNIEXPORT void JNICALL
Java_dev_spellboundfit_service_WhisperEngine_nativeFree(JNIEnv *, jclass, jlong handle) {
    whisper_free(reinterpret_cast<whisper_context *>(handle));
}

// The text as UTF-8 bytes (JNI strings are not plain UTF-8), empty when
// nothing was said, null on failure.
extern "C" JNIEXPORT jbyteArray JNICALL
Java_dev_spellboundfit_service_WhisperEngine_nativeTranscribe(JNIEnv *env, jclass, jlong handle,
                                                              jshortArray pcm, jstring language, jint threads) {
    auto *ctx = reinterpret_cast<whisper_context *>(handle);
    if (ctx == nullptr || pcm == nullptr || language == nullptr) return nullptr;
    const jsize n = env->GetArrayLength(pcm);
    // At least a second and a bit: whisper ignores anything shorter.
    std::vector<float> samples(static_cast<size_t>(std::max<jsize>(n, kRate * 5 / 4)), 0.0f);
    jshort *raw = env->GetShortArrayElements(pcm, nullptr);
    if (raw == nullptr) return nullptr;
    for (jsize i = 0; i < n; i++) samples[i] = static_cast<float>(raw[i]) / 32768.0f;
    env->ReleaseShortArrayElements(pcm, raw, JNI_ABORT);

    const char *lang = env->GetStringUTFChars(language, nullptr);
    if (lang == nullptr) return nullptr;
    whisper_full_params params = whisper_full_default_params(WHISPER_SAMPLING_GREEDY);
    params.language = whisper_lang_id(lang) >= 0 ? lang : "auto";
    params.n_threads = threads;
    // The whole 30 s context, although the speech is short: half of it takes
    // half the time, but gets words wrong (tried on a Pixel 10).
    params.audio_ctx = 0;
    params.greedy.best_of = 1;
    params.temperature_inc = 0.0f;  // no second tries: the wearer is waiting
    params.no_context = true;
    params.no_timestamps = true;
    params.suppress_nst = true;     // no "[music]"
    params.max_tokens = 224;
    params.print_progress = false;
    params.print_realtime = false;
    params.print_special = false;
    params.print_timestamps = false;
    const int rc = whisper_full(ctx, params, samples.data(), static_cast<int>(samples.size()));
    env->ReleaseStringUTFChars(language, lang);
    if (rc != 0) return nullptr;

    std::string text;
    for (int i = 0; i < whisper_full_n_segments(ctx); i++) {
        if (whisper_full_get_segment_no_speech_prob(ctx, i) > 0.6f) continue;
        text += whisper_full_get_segment_text(ctx, i);
    }
    jbyteArray out = env->NewByteArray(static_cast<jsize>(text.size()));
    if (out != nullptr) {
        env->SetByteArrayRegion(out, 0, static_cast<jsize>(text.size()),
                                reinterpret_cast<const jbyte *>(text.data()));
    }
    return out;
}
