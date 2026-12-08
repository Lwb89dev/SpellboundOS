#include <jni.h>
#include <stdlib.h>
#include <string.h>
#include "_cgo_export.h"

int isSignerCallActive(JNIEnv *env, jobject owner, jlong id) {
    jclass cls = (*env)->GetObjectClass(env, owner);
    if (!cls) return 0;
    jmethodID method = (*env)->GetMethodID(env, cls, "isCallActive", "(J)Z");
    jboolean active = method ? (*env)->CallBooleanMethod(env, owner, method, id) : JNI_FALSE;
    (*env)->DeleteLocalRef(env, cls);
    return active == JNI_TRUE;
}

void notifySignerAuth(JNIEnv *env, jobject owner, jlong id, char *url) {
    jclass cls = (*env)->GetObjectClass(env, owner);
    if (!cls) return;
    jmethodID callback = (*env)->GetMethodID(env, cls, "onSignerAuthorization", "(JLjava/lang/String;)V");
    if (callback) {
        jstring value = (*env)->NewStringUTF(env, url);
        if (value) {
            (*env)->CallVoidMethod(env, owner, callback, id, value);
            (*env)->DeleteLocalRef(env, value);
        }
    }
    (*env)->DeleteLocalRef(env, cls);
}

static void wipe(void *data, size_t length) {
    volatile unsigned char *cursor = data;
    for (size_t i = 0; i < length; i++) cursor[i] = 0;
}

JNIEXPORT jbyteArray JNICALL Java_dev_spellboundfit_nostr_NostrIdentity_process(
        JNIEnv *env, jobject owner, jlong id, jbyteArray input) {
    if (!input) return NULL;
    jsize length = (*env)->GetArrayLength(env, input);
    char request[16 * 1024];
    if (length > sizeof(request)) return NULL;
    (*env)->GetByteArrayRegion(env, input, 0, length, (jbyte *)request);
    if ((*env)->ExceptionCheck(env)) return NULL;
    char *result = processNostr(env, owner, id, request, length);
    wipe(request, length);
    length = (jsize)strlen(result);
    jbyteArray output = (*env)->NewByteArray(env, length);
    if (output) (*env)->SetByteArrayRegion(env, output, 0, length, (jbyte *)result);
    wipe(result, length);
    free(result);
    return output;
}

JNIEXPORT void JNICALL Java_dev_spellboundfit_nostr_NostrIdentity_cancel(
        JNIEnv *env, jobject owner, jlong id) {
    cancelNostr(id);
}
