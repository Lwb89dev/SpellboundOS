// The light speech recogniser: tinyasr (Apache-2.0), one small model for a few
// languages each. Kept apart from the JNI layer so that it can be tried
// without a phone (tiny_try.cpp).
#pragma once

#include <cstddef>
#include <string>

struct tinyasr_models;

// The model and the voice detector, as files; null when either does not load.
tinyasr_models *tiny_load(const char *model, const char *vad);
void tiny_free(tinyasr_models *models);

// The words of 16 kHz speech in one language, as UTF-8. False when the model
// does not have the language.
bool tiny_transcribe(const tinyasr_models *models, const char *language, const float *pcm, size_t n,
                     std::string &text);
