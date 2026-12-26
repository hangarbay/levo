use rand::RngCore;
use serde::Serialize;
use std::net::{SocketAddr, TcpListener, TcpStream};
use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::sync::Mutex;
use std::thread;
use std::time::{Duration, Instant};
use tauri::{Manager, RunEvent, State};

// The Go API is compiled by build.rs and embedded here, so the desktop app is
// one self-contained executable (plus its local SQLite database).
const SIDECAR: &[u8] = include_bytes!(concat!(env!("OUT_DIR"), "/levo-sidecar"));

struct RuntimeState {
    connection: Mutex<Option<Connection>>,
    child: Mutex<Option<Child>>,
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
    if let Some(mut child) = child {
        let _ = child.kill();
        let _ = child.wait();
    }
    if let Ok(mut connection) = state.connection.lock() {
        *connection = None;
    }
    Ok(())
}

fn install_sidecar(dir: &Path) -> Result<PathBuf, Box<dyn std::error::Error>> {
    let name = if cfg!(windows) { "levo.exe" } else { "levo" };
    let path = dir.join(name);
    std::fs::write(&path, SIDECAR)?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let mut perms = std::fs::metadata(&path)?.permissions();
        perms.set_mode(0o755);
        std::fs::set_permissions(&path, perms)?;
    }
    Ok(path)
}

fn start_sidecar<R: tauri::Runtime>(handle: &tauri::AppHandle<R>) -> Result<(), Box<dyn std::error::Error>> {
    let data_dir: PathBuf = handle.path().app_data_dir()?;
    std::fs::create_dir_all(&data_dir)?;
    let db_path = data_dir.join("levo.db");
    let sidecar_path = install_sidecar(&data_dir)?;

    let listener = TcpListener::bind(("127.0.0.1", 0))?;
    let port = listener.local_addr()?.port();
    drop(listener);

    let mut token_bytes = [0u8; 32];
    rand::thread_rng().fill_bytes(&mut token_bytes);
    let token = hex_encode(&token_bytes);
    let address = format!("127.0.0.1:{port}");

    let db_arg = db_path.to_string_lossy().into_owned();
    let mut command = Command::new(&sidecar_path);
    command
        .args([
            "serve",
            "--addr",
            address.as_str(),
            "--db",
            db_arg.as_str(),
            "--token",
            token.as_str(),
        ])
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null());
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        const CREATE_NO_WINDOW: u32 = 0x0800_0000;
        command.creation_flags(CREATE_NO_WINDOW);
    }
    let child = command.spawn()?;

    let state = handle.state::<RuntimeState>();
    *state
        .child
        .lock()
        .map_err(|_| "desktop process state is unavailable")? = Some(child);

    let socket: SocketAddr = address.parse()?;
    let deadline = Instant::now() + Duration::from_secs(10);
    loop {
        {
            let mut child = state
                .child
                .lock()
                .map_err(|_| "desktop process state is unavailable")?;
            let exited = match child.as_mut() {
                Some(process) => match process.try_wait() {
                    Ok(Some(status)) => Some(format!("Levo API exited during startup ({status})")),
                    Ok(None) => None,
                    Err(error) => Some(format!("Levo API startup failed: {error}")),
                },
                None => Some("Levo API is not running".to_string()),
            };
            if let Some(message) = exited {
                *child = None;
                return Err(message.into());
            }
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
        .manage(RuntimeState {
            connection: Mutex::new(None),
            child: Mutex::new(None),
            startup_error: Mutex::new(None),
        })
        .invoke_handler(tauri::generate_handler![levo_connection, levo_stop])
        .setup(|app| {
            if let Err(error) = start_sidecar(app.handle()) {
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
