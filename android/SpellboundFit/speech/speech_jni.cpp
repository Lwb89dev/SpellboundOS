// JNI for dev.spellboundfit.service.SpeechEngine: load a model, turn 16 kHz
// speech into text, free the model; once for Parakeet, once for the light
// recogniser (tiny.h). Calls are serialised by the Java side.
#include <asm/hwcap.h>
#include <jni.h>
#include <sys/auxv.h>

#include <algorithm>
#include <string>
#include <vector>

#include "parakeet.h"
#include "tiny.h"

namespace {

constexpr int kRate = PARAKEET_SAMPLE_RATE;

void quiet(enum ggml_log_level, const char *, void *) {}

// Half a second of silence at the end, or the last word may be dropped.
bool samples_of(JNIEnv *env, jshortArray pcm, std::vector<float> &samples) {
    const jsize n = env->GetArrayLength(pcm);
    samples.assign(static_cast<size_t>(std::max<jsize>(n + kRate / 2, kRate)), 0.0f);
    jshort *raw = env->GetShortArrayElements(pcm, nullptr);
    if (raw == nullptr) return false;
    for (jsize i = 0; i < n; i++) samples[i] = static_cast<float>(raw[i]) / 32768.0f;
    env->ReleaseShortArrayElements(pcm, raw, JNI_ABORT);
    return true;
}

// JNI strings are not plain UTF-8, so the text goes up as bytes.
jbyteArray bytes_of(JNIEnv *env, const std::string &text) {
    jbyteArray out = env->NewByteArray(static_cast<jsize>(text.size()));
    if (out != nullptr) {
        env->SetByteArrayRegion(out, 0, static_cast<jsize>(text.size()),
                                reinterpret_cast<const jbyte *>(text.data()));
    }
    return out;
}

}  // namespace

extern "C" JNIEXPORT jboolean JNICALL
Java_dev_spellboundfit_service_SpeechEngine_nativeSupported(JNIEnv *, jclass) {
    const unsigned long cap = getauxval(AT_HWCAP);
    return (cap & HWCAP_ASIMDDP) != 0 && (cap & HWCAP_ASIMDHP) != 0;
}

extern "C" JNIEXPORT jlong JNICALL
Java_dev_spellboundfit_service_SpeechEngine_nativeLoad(JNIEnv *env, jclass, jstring path) {
    parakeet_log_set(quiet, nullptr);
    const char *p = env->GetStringUTFChars(path, nullptr);
    if (p == nullptr) return 0;
    parakeet_context_params params = parakeet_context_default_params();
    params.use_gpu = false;
    parakeet_context *ctx = parakeet_init_from_file_with_params(p, params);
    env->ReleaseStringUTFChars(path, p);
    return reinterpret_cast<jlong>(ctx);
}

extern "C" JNIEXPORT void JNICALL
Java_dev_spellboundfit_service_SpeechEngine_nativeFree(JNIEnv *, jclass, jlong handle) {
    parakeet_free(reinterpret_cast<parakeet_context *>(handle));
}

// The text as UTF-8 bytes, empty when
// nothing was said, null on failure. The model finds the language by itself.
extern "C" JNIEXPORT jbyteArray JNICALL
Java_dev_spellboundfit_service_SpeechEngine_nativeTranscribe(JNIEnv *env, jclass, jlong handle,
                                                             jshortArray pcm, jint threads) {
    auto *ctx = reinterpret_cast<parakeet_context *>(handle);
    if (ctx == nullptr || pcm == nullptr) return nullptr;
    std::vector<float> samples;
    if (!samples_of(env, pcm, samples)) return nullptr;

    parakeet_full_params params = parakeet_full_default_params(PARAKEET_SAMPLING_GREEDY);
    params.n_threads = threads;
    params.no_context = true;
    if (parakeet_full(ctx, params, samples.data(), static_cast<int>(samples.size())) != 0) return nullptr;

    std::string text;
    for (int i = 0; i < parakeet_full_n_segments(ctx); i++) text += parakeet_full_get_segment_text(ctx, i);
    return bytes_of(env, text);
}

extern "C" JNIEXPORT jlong JNICALL
Java_dev_spellboundfit_service_SpeechEngine_nativeLoadLight(JNIEnv *env, jclass, jstring model, jstring vad) {
    const char *m = env->GetStringUTFChars(model, nullptr);
    if (m == nullptr) return 0;
    const char *v = env->GetStringUTFChars(vad, nullptr);
    tinyasr_models *models = v == nullptr ? nullptr : tiny_load(m, v);
    if (v != nullptr) env->ReleaseStringUTFChars(vad, v);
    env->ReleaseStringUTFChars(model, m);
    return reinterpret_cast<jlong>(models);
}

extern "C" JNIEXPORT void JNICALL
Java_dev_spellboundfit_service_SpeechEngine_nativeFreeLight(JNIEnv *, jclass, jlong handle) {
    tiny_free(reinterpret_cast<tinyasr_models *>(handle));
}

// As nativeTranscribe, in the one language given.
extern "C" JNIEXPORT jbyteArray JNICALL
Java_dev_spellboundfit_service_SpeechEngine_nativeTranscribeLight(JNIEnv *env, jclass, jlong handle,
                                                                  jshortArray pcm, jstring language) {
    auto *models = reinterpret_cast<tinyasr_models *>(handle);
    if (models == nullptr || pcm == nullptr || language == nullptr) return nullptr;
    std::vector<float> samples;
    if (!samples_of(env, pcm, samples)) return nullptr;
    const char *lang = env->GetStringUTFChars(language, nullptr);
    if (lang == nullptr) return nullptr;
    std::string text;
    const bool ok = tiny_transcribe(models, lang, samples.data(), samples.size(), text);
    env->ReleaseStringUTFChars(language, lang);
    return ok ? bytes_of(env, text) : nullptr;
}
