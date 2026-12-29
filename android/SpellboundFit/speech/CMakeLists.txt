# The on-phone speech recognisers: the Parakeet part of whisper.cpp (MIT) and tinyasr (Apache-2.0),
# pinned and fetched by build_apk.py, behind a small JNI layer. One self-contained library.
cmake_minimum_required(VERSION 3.22)
project(spellbound_speech C CXX)

# Plain set() wins over the options of whisper.cpp and ggml.
set(CMAKE_POLICY_DEFAULT_CMP0077 NEW)
set(WHISPER_SRC "" CACHE PATH "whisper.cpp source tree")
set(BUILD_SHARED_LIBS OFF)
set(CMAKE_POSITION_INDEPENDENT_CODE ON)
set(GGML_NATIVE OFF)
set(GGML_OPENMP OFF)
# Every arm64 phone with Android 8 that is fast enough for this has these;
# the JNI layer checks before it runs anything.
set(GGML_CPU_ARM_ARCH "armv8.2-a+dotprod+fp16")
set(WHISPER_BUILD_TESTS OFF)
set(WHISPER_BUILD_EXAMPLES OFF)
set(WHISPER_BUILD_SERVER OFF)
# Assertions carry file names: keep the folders of whoever builds it out of the APK.
add_compile_options("-ffile-prefix-map=${WHISPER_SRC}/=" "-ffile-prefix-map=${CMAKE_CURRENT_SOURCE_DIR}/=")
add_subdirectory("${WHISPER_SRC}" whisper.cpp EXCLUDE_FROM_ALL)

# build_apk.py compiles tinyasr (Rust) to a static library first.
set(TINYASR_SRC "" CACHE PATH "tinyasr source tree")
set(TINYASR_LIB "" CACHE FILEPATH "tinyasr static library")

add_library(spellbound_speech SHARED speech_jni.cpp tiny.cpp)
set_source_files_properties(speech_jni.cpp tiny.cpp PROPERTIES OBJECT_DEPENDS "${TINYASR_LIB}")
target_include_directories(spellbound_speech PRIVATE "${TINYASR_SRC}/include")
target_link_libraries(spellbound_speech PRIVATE parakeet "${TINYASR_LIB}" dl)
target_compile_options(spellbound_speech PRIVATE -Wall -Wextra -fvisibility=hidden)
target_link_options(spellbound_speech PRIVATE -Wl,--exclude-libs,ALL -Wl,--gc-sections -Wl,-z,max-page-size=16384 -s)
