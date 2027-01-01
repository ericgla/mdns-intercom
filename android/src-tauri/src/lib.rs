use tauri::plugin::{Builder, TauriPlugin};
use tauri::Wry;

/// The page calls the Kotlin class IntercomPlugin through this. That class controls the
/// background service, which runs the intercom itself.
fn intercom() -> TauriPlugin<Wry> {
    Builder::new("intercom")
        .setup(|_app, _api| {
            #[cfg(target_os = "android")]
            _api.register_android_plugin("io.github.ericgla.mdnsintercom", "IntercomPlugin")?;
            Ok(())
        })
        .build()
}

#[cfg_attr(mobile, tauri::mobile_entry_point)]
pub fn run() {
    tauri::Builder::default()
        .plugin(intercom())
        .run(tauri::generate_context!())
        .expect("error while running the app");
}
