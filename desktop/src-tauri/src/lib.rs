use rand::RngCore;
use serde::Serialize;
use std::net::{SocketAddr, TcpListener, TcpStream};
use std::path::PathBuf;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::thread;
use std::time::{Duration, Instant};
use tauri::{Manager, RunEvent, State};
use tauri_plugin_shell::process::{CommandChild, CommandEvent};
use tauri_plugin_shell::ShellExt;

struct RuntimeState {
    connection: Mutex<Option<Connection>>,
    child: Mutex<Option<CommandChild>>,
    startup_error: Mutex<Option<String>>,
}

struct Connection {
    base_url: String,
    token: String,
}

#[derive(Serialize)]
struct ConnectionInfo {
    base_url: String,
    token: String,
}

#[tauri::command]
fn levo_connection(state: State<'_, RuntimeState>) -> Result<ConnectionInfo, String> {
    let connection = state
        .connection
        .lock()
        .map_err(|_| "desktop connection state is unavailable".to_string())?;
    let Some(connection) = connection.as_ref() else {
        if let Ok(error) = state.startup_error.lock() {
            if let Some(message) = error.as_ref() {
                return Err(message.clone());
            }
        }
        return Err("Levo API is not running".to_string());
    };
    Ok(ConnectionInfo {
        base_url: connection.base_url.clone(),
        token: connection.token.clone(),
    })
}

#[tauri::command]
fn levo_stop(state: State<'_, RuntimeState>) -> Result<(), String> {
    stop_child(&state)
}

fn stop_child(state: &RuntimeState) -> Result<(), String> {
    let child = state
        .child
        .lock()
        .map_err(|_| "desktop process state is unavailable".to_string())?
        .take();
    if let Some(child) = child {
        child
            .kill()
            .map_err(|error| format!("failed to stop Levo API: {error}"))?;
    }
    if let Ok(mut connection) = state.connection.lock() {
        *connection = None;
    }
    Ok(())
}

fn start_sidecar(app: &tauri::App) -> Result<(), Box<dyn std::error::Error>> {
    let handle = app.handle();
    let data_dir: PathBuf = handle.path().app_data_dir()?;
    std::fs::create_dir_all(&data_dir)?;
    let db_path = data_dir.join("levo.db");

    let listener = TcpListener::bind(("127.0.0.1", 0))?;
    let port = listener.local_addr()?.port();
    drop(listener);

    let mut token_bytes = [0u8; 32];
    rand::thread_rng().fill_bytes(&mut token_bytes);
    let token = hex_encode(&token_bytes);
    let address = format!("127.0.0.1:{port}");
    let (mut events, child) = handle
        .shell()
        .sidecar("levo")?
        .args([
            "serve".to_string(),
            "--addr".to_string(),
            address.clone(),
            "--db".to_string(),
            db_path.to_string_lossy().into_owned(),
            "--token".to_string(),
            token.clone(),
        ])
        .spawn()?;

    let state = handle.state::<RuntimeState>();
    *state
        .child
        .lock()
        .map_err(|_| "desktop process state is unavailable")? = Some(child);

    let exited = Arc::new(AtomicBool::new(false));
    let exited_watcher = Arc::clone(&exited);
    tauri::async_runtime::spawn(async move {
        while let Some(event) = events.recv().await {
            match event {
                CommandEvent::Terminated(payload) => {
                    eprintln!("Levo API exited unexpectedly: {:?}", payload.code);
                    exited_watcher.store(true, Ordering::SeqCst);
                    break;
                }
                CommandEvent::Error(error) => {
                    eprintln!("Levo API process error: {error}");
                    exited_watcher.store(true, Ordering::SeqCst);
                    break;
                }
                _ => {}
            }
        }
    });

    let socket: SocketAddr = address.parse()?;
    let deadline = Instant::now() + Duration::from_secs(10);
    loop {
        if exited.load(Ordering::SeqCst) {
            let _ = stop_child(&state);
            return Err("Levo API exited during startup".into());
        }
        if TcpStream::connect_timeout(&socket, Duration::from_millis(150)).is_ok() {
            *state
                .connection
                .lock()
                .map_err(|_| "desktop connection state is unavailable")? = Some(Connection {
                base_url: format!("http://{address}"),
                token,
            });
            return Ok(());
        }
        if Instant::now() >= deadline {
            let _ = stop_child(&state);
            return Err("Levo API did not become ready within 10 seconds".into());
        }
        thread::sleep(Duration::from_millis(100));
    }
}

fn hex_encode(bytes: &[u8]) -> String {
    const HEX: &[u8; 16] = b"0123456789abcdef";
    let mut encoded = String::with_capacity(bytes.len() * 2);
    for byte in bytes {
        encoded.push(HEX[(byte >> 4) as usize] as char);
        encoded.push(HEX[(byte & 0x0f) as usize] as char);
    }
    encoded
}

#[cfg_attr(mobile, tauri::mobile_entry_point)]
pub fn run() {
    tauri::Builder::default()
        .plugin(tauri_plugin_shell::init())
        .manage(RuntimeState {
            connection: Mutex::new(None),
            child: Mutex::new(None),
            startup_error: Mutex::new(None),
        })
        .invoke_handler(tauri::generate_handler![levo_connection, levo_stop])
        .setup(|app| {
            if let Err(error) = start_sidecar(app) {
                eprintln!("Levo API startup failed: {error}");
                if let Ok(mut startup_error) = app.state::<RuntimeState>().startup_error.lock() {
                    *startup_error = Some(format!("Levo API startup failed: {error}"));
                }
            }
            Ok(())
        })
        .build(tauri::generate_context!())
        .expect("failed to build Levo desktop application")
        .run(|app_handle, event| {
            if matches!(event, RunEvent::Exit | RunEvent::ExitRequested { .. }) {
                let state = app_handle.state::<RuntimeState>();
                let _ = stop_child(&state);
            }
        });
}
