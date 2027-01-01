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

## Release

GitHub builds and signs the app (`.github/workflows/android.yml`). It needs the key from above as two repository secrets. Each command sends the value straight to GitHub, and the second one asks for the password:

```sh
base64 -w0 ~/mdns-intercom.jks | gh secret set ANDROID_KEYSTORE
gh secret set ANDROID_KEYSTORE_PASSWORD
```

- **To test**, run the workflow by hand: `gh workflow run android.yml`. The signed APK is an artifact of the run.
- **To release**, give the version a section in `CHANGELOG.md`, then push a tag such as `v1.1.0`. This creates a GitHub release with the APK and also publishes the Docker image.
