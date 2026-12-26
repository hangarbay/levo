// Levo desktop shell: a native window over the local token-protected HTTP
// API. All commands still go through the Go runtime's typed surface; the
// shell holds no policy, executor, or provider logic.
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

fn main() {
    levo_desktop_lib::run()
}
