#include "tiny.h"

#include <cstdint>

#include "tinyasr.h"

namespace {

void put_utf8(std::string &out, uint32_t c) {
    if (c < 0x80) {
        out += static_cast<char>(c);
    } else if (c < 0x800) {
        out += static_cast<char>(0xC0 | c >> 6);
        out += static_cast<char>(0x80 | (c & 0x3F));
    } else {
        out += static_cast<char>(0xE0 | c >> 12);
        out += static_cast<char>(0x80 | (c >> 6 & 0x3F));
        out += static_cast<char>(0x80 | (c & 0x3F));
    }
}

// The JSON string that starts at p (after its quote); p ends after the closing
// one. The library escapes only quotes, backslashes and control characters.
std::string json_string(const char *&p) {
    std::string out;
    while (*p != '\0' && *p != '"') {
        if (*p != '\\') {
            out += *p++;
            continue;
        }
        p++;
        if (*p == 'u') {
            uint32_t c = 0;
            int digits = 0;
            for (p++; digits < 4; digits++, p++) {
                const char h = *p;
                if (h >= '0' && h <= '9') c = c << 4 | static_cast<uint32_t>(h - '0');
                else if (h >= 'a' && h <= 'f') c = c << 4 | static_cast<uint32_t>(h - 'a' + 10);
                else if (h >= 'A' && h <= 'F') c = c << 4 | static_cast<uint32_t>(h - 'A' + 10);
                else break;
            }
            put_utf8(out, c);
        } else if (*p != '\0') {
            const char c = *p++;
            out += c == 'n' ? '\n' : c == 't' ? '\t' : c == 'r' ? '\r' : c;
        }
    }
    if (*p == '"') p++;
    return out;
}

// Adds the words of [{"text":"...","start":s,"end":s,"join":true}, ...]: "join"
// marks one written without a space before it (Chinese, Japanese).
void add_words(const char *p, std::string &text) {
    std::string word;
    bool open = false, join = false;
    while (*p != '\0') {
        const char c = *p++;
        if (c == '{') {
            word.clear();
            open = true;
            join = false;
        } else if (c == '}' && open) {
            if (!word.empty()) {
                if (!join && !text.empty()) text += ' ';
                text += word;
            }
            open = false;
        } else if (c == '"') {
            const std::string key = json_string(p);
            while (*p == ':' || *p == ' ') p++;
            if (key == "text" && *p == '"') word = json_string(++p);
            else if (key == "join") join = *p == 't';
        }
    }
}

}  // namespace

tinyasr_models *tiny_load(const char *model, const char *vad) {
    return tinyasr_load_file(model, vad, nullptr, 0);
}

void tiny_free(tinyasr_models *models) { tinyasr_free(models); }

bool tiny_transcribe(const tinyasr_models *models, const char *language, const float *pcm, size_t n,
                     std::string &text) {
    tinyasr_file *file = tinyasr_file_new(models, language, 0, nullptr, 0);
    if (file == nullptr) return false;
    tinyasr_file_push(file, pcm, n);
    tinyasr_file_finish(file);
    while (const char *words = tinyasr_file_next(file)) add_words(words, text);
    tinyasr_file_free(file);
    return true;
}
