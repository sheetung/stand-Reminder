// Prevents an extra console window on Windows in release builds.
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use std::fs::File;
use std::io::{BufRead, BufReader, Write};
use std::os::windows::io::FromRawHandle;
use std::sync::mpsc::{self, Sender, SyncSender};
use std::thread;
use std::time::Duration;

use serde::{Deserialize, Serialize};
use serde_json::Value;
use tauri::{Manager, State};
use windows_sys::Win32::Foundation::INVALID_HANDLE_VALUE;
use windows_sys::Win32::Storage::FileSystem::{
    CreateFileW, FILE_GENERIC_READ, FILE_GENERIC_WRITE, OPEN_EXISTING,
};

/// The Go process owns the reminder engine and data. This executable contains
/// the embedded page and a private pipe client; there is no HTTP server.
fn main() {
    let (sender, receiver) = mpsc::channel::<BridgeCall>();
    thread::spawn(move || bridge_loop(receiver));

    tauri::Builder::default()
        .manage(Bridge { sender })
        .plugin(tauri_plugin_single_instance::init(|app, _argv, _cwd| {
            if let Some(window) = app.get_webview_window("main") {
                let _ = window.unminimize();
                let _ = window.show();
                let _ = window.set_focus();
            }
        }))
        .invoke_handler(tauri::generate_handler![
            show_main_window,
            control_center_request
        ])
        .run(tauri::generate_context!())
        .expect("error while running the control center");
}

struct Bridge {
    sender: Sender<BridgeCall>,
}

struct BridgeCall {
    request: RpcRequest,
    response: SyncSender<RpcResponse>,
}

#[derive(Serialize, Deserialize)]
struct RpcRequest {
    method: String,
    path: String,
    body: Option<Value>,
}

#[derive(Serialize, Deserialize)]
struct RpcResponse {
    status: u16,
    body: Value,
}

#[tauri::command]
async fn control_center_request(
    request: RpcRequest,
    bridge: State<'_, Bridge>,
) -> Result<RpcResponse, String> {
    let sender = bridge.sender.clone();
    tauri::async_runtime::spawn_blocking(move || {
        let (response, receive) = mpsc::sync_channel(1);
        sender
            .send(BridgeCall { request, response })
            .map_err(|_| "The desktop service is unavailable.".to_string())?;
        receive
            .recv()
            .map_err(|_| "The desktop service stopped responding.".to_string())
    })
    .await
    .map_err(|error| error.to_string())?
}

fn bridge_loop(receiver: mpsc::Receiver<BridgeCall>) {
    let mut connection: Option<BufReader<File>> = None;
    while let Ok(call) = receiver.recv() {
        let result = send_request(&mut connection, &call.request);
        let _ = call.response.send(result);
    }
}

fn send_request(connection: &mut Option<BufReader<File>>, request: &RpcRequest) -> RpcResponse {
    // Only GET is safe to replay automatically. An action or config write may
    // already have run on the service even if its response was lost.
    let can_retry = request.method.eq_ignore_ascii_case("GET");
    for attempt in 0..2 {
        if connection.is_none() {
            match connect() {
                Ok(stream) => *connection = Some(BufReader::new(stream)),
                Err(error) => {
                    return RpcResponse {
                        status: 503,
                        body: Value::String(error),
                    }
                }
            }
        }
        let stream = connection.as_mut().expect("pipe connected");
        let result = (|| -> Result<RpcResponse, String> {
            let mut encoded = serde_json::to_vec(request).map_err(|error| error.to_string())?;
            encoded.push(b'\n');
            stream
                .get_mut()
                .write_all(&encoded)
                .map_err(|error| error.to_string())?;
            stream
                .get_mut()
                .flush()
                .map_err(|error| error.to_string())?;
            let mut response = String::new();
            stream
                .read_line(&mut response)
                .map_err(|error| error.to_string())?;
            if response.is_empty() {
                return Err("The desktop service closed the connection.".to_string());
            }
            serde_json::from_str(&response).map_err(|error| error.to_string())
        })();
        match result {
            Ok(response) => return response,
            Err(_) if attempt == 0 && can_retry => *connection = None,
            Err(error) => {
                return RpcResponse {
                    status: 503,
                    body: Value::String(error),
                }
            }
        }
    }
    unreachable!()
}

fn connect() -> Result<File, String> {
    let pipe_name = std::env::var("STAND_REMINDER_PIPE")
        .map_err(|_| "Stand Reminder must start the desktop control center.".to_string())?;
    let wide: Vec<u16> = pipe_name.encode_utf16().chain(std::iter::once(0)).collect();
    // The tray can open the shell just before the Go pipe starts listening.
    let mut last_error = 0;
    for _ in 0..30 {
        let handle = unsafe {
            CreateFileW(
                wide.as_ptr(),
                FILE_GENERIC_READ | FILE_GENERIC_WRITE,
                0,
                std::ptr::null(),
                OPEN_EXISTING,
                0,
                std::ptr::null_mut(),
            )
        };
        if handle != INVALID_HANDLE_VALUE {
            // The Go service creates a byte-mode pipe and both sides exchange
            // newline-delimited JSON, so no message-mode switch is needed.
            return Ok(unsafe { File::from_raw_handle(handle as *mut std::ffi::c_void) });
        }
        last_error = unsafe { windows_sys::Win32::Foundation::GetLastError() };
        thread::sleep(Duration::from_millis(100));
    }
    Err(format!(
        "Could not connect to Stand Reminder (Windows error {last_error})."
    ))
}

/// Reveal the shell only after the page has rendered, so the window never
/// appears as an empty frame. The frontend calls this once it is ready.
#[tauri::command]
fn show_main_window(window: tauri::WebviewWindow, theme: String) -> Result<(), String> {
    let color = if theme == "light" {
        (243, 245, 248)
    } else {
        (8, 9, 10)
    };
    let background =
        window.set_background_color(Some(tauri::window::Color(color.0, color.1, color.2, 255)));
    window.show().map_err(|e| e.to_string())?;
    background.map_err(|e| e.to_string())
}
