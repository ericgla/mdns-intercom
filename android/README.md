# mDNS Intercom for Android

A native Android app, built with [Tauri 2](https://v2.tauri.app). It needs no server: the phone is an intercom device by itself. It finds and calls TECHO5 devices, browsers that use an mDNS Intercom server, and other phones with this app.

## How it works

- **The page** is the same one as on the web, from `ui/`. Tauri shows it from inside the app.
- **The intercom** is the Go program from this repository, built as `libintercom.so`. `app.go` and `jni_android.go` start it with the page as its only browser.
- **The background service** (`IntercomService.kt`) runs that program in its own process, so that calls and broadcasts arrive while the app is closed. Android shows a permanent notification for it.
- **`IntercomPlugin.kt`** lets the page control the service and ask for permissions. `ui/src/lib/native.ts` is the other end.

Android code is in `src-tauri/gen/android/app/src/main`. Tauri generates the files in `generated/`; the rest is edited by hand.

## Build

You need the Android SDK with an NDK (version 28 or later), Rust with the Android targets, Go, Node and Java 17 or 21.

```sh
rustup target add aarch64-linux-android armv7-linux-androideabi x86_64-linux-android
./build.sh                 # release, for all phones
./build.sh debug x86_64    # for an emulator
```

The script prints where the APK is. Android installs a release only if it is signed. To sign it, create a key once, keep it safe and back it up, because updates must use the same one:

```sh
keytool -genkeypair -v -keystore ~/mdns-intercom.jks -keyalg RSA -keysize 4096 -validity 10000 -alias intercom
```

Then put this in `src-tauri/gen/android/keystore.properties`, which Git ignores:

```properties
storeFile=/home/you/mdns-intercom.jks
keyAlias=intercom
password=the password you chose
```
