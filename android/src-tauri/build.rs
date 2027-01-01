fn main() {
    // These commands are in IntercomPlugin.kt.
    let intercom = tauri_build::InlinedPlugin::new()
        .default_permission(tauri_build::DefaultPermissionRule::AllowAllCommands)
        .commands(&[
        "status", "setup", "stop", "allow", "clear", "take_answer", "talking", "theme",
    ]);
    tauri_build::try_build(tauri_build::Attributes::new().plugin("intercom", intercom))
        .expect("tauri build script");
}
