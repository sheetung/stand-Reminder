fn main() {
    // Register the app's own commands so the capability file can grant them.
    // Without this the command is not part of the app manifest and the
    // frontend cannot invoke it.
    let attributes = tauri_build::Attributes::new().app_manifest(
        tauri_build::AppManifest::new().commands(&["show_main_window", "control_center_request"]),
    );
    tauri_build::try_build(attributes).expect("failed to run tauri-build");
}
