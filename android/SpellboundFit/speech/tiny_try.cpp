// Runs the light recogniser on raw 16 kHz 16-bit mono files, on the computer:
//   tiny_try <model.tzf> <silero_vad.onnx> <language> <file.pcm>...
// Not part of the app (README.md says how to build it).
#include <chrono>
#include <cstdint>
#include <cstdio>
#include <string>
#include <vector>

#include "tiny.h"

int main(int argc, char **argv) {
    if (argc < 5) return 2;
    tinyasr_models *models = tiny_load(argv[1], argv[2]);
    if (models == nullptr) {
        std::puts("the model does not load");
        return 1;
    }
    int failed = 0;
    for (int i = 4; i < argc; i++) {
        std::FILE *in = std::fopen(argv[i], "rb");
        if (in == nullptr) return 1;
        std::vector<float> pcm;
        int16_t block[4096];
        for (size_t n; (n = std::fread(block, 2, 4096, in)) > 0;) {
            for (size_t k = 0; k < n; k++) pcm.push_back(static_cast<float>(block[k]) / 32768.0f);
        }
        std::fclose(in);
        std::string text;
        const auto start = std::chrono::steady_clock::now();
        const bool ok = tiny_transcribe(models, argv[3], pcm.data(), pcm.size(), text);
        const auto ms = std::chrono::duration_cast<std::chrono::milliseconds>(std::chrono::steady_clock::now() - start);
        std::printf("%s\t%.1f s in %lld ms\t%s\n", argv[i], static_cast<double>(pcm.size()) / 16000,
                    static_cast<long long>(ms.count()), ok ? text.c_str() : "(language not in the model)");
        failed += !ok;
    }
    tiny_free(models);
    return failed != 0;
}
