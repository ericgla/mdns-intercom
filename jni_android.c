// The Kotlin class io.github.ericgla.mdnsintercom.Native calls these.
#include <jni.h>
#include <stdlib.h>
#include <string.h>
#include "_cgo_export.h"

#define NATIVE(name) Java_io_github_ericgla_mdnsintercom_Native_##name

static jstring taken(JNIEnv *env, char *text) {
	jstring result = text ? (*env)->NewStringUTF(env, text) : NULL;
	free(text);
	return result;
}

JNIEXPORT jstring JNICALL NATIVE(start)(JNIEnv *env, jobject self, jstring dir) {
	const char *path = (*env)->GetStringUTFChars(env, dir, NULL);
	char *result = goStart((char *)path);
	(*env)->ReleaseStringUTFChars(env, dir, path);
	return taken(env, result);
}

JNIEXPORT void JNICALL NATIVE(network)(JNIEnv *env, jobject self, jstring ip, jstring name, jint index) {
	const char *address = (*env)->GetStringUTFChars(env, ip, NULL);
	const char *iface = (*env)->GetStringUTFChars(env, name, NULL);
	goNetwork((char *)address, (char *)iface, index);
	(*env)->ReleaseStringUTFChars(env, ip, address);
	(*env)->ReleaseStringUTFChars(env, name, iface);
}

// Bytes, because NewStringUTF does not accept every character that a broadcast can contain.
JNIEXPORT jbyteArray JNICALL NATIVE(nextEvent)(JNIEnv *env, jobject self) {
	char *text = goNextEvent();
	if (!text) return NULL;
	jsize length = (jsize)strlen(text);
	jbyteArray result = (*env)->NewByteArray(env, length);
	if (result) (*env)->SetByteArrayRegion(env, result, 0, length, (const jbyte *)text);
	free(text);
	return result;
}

JNIEXPORT void JNICALL NATIVE(decline)(JNIEnv *env, jobject self) { goDecline(); }
