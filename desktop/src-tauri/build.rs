use std::env;
use std::path::PathBuf;
use std::process::Command;

fn main() {
    println!("cargo:rerun-if-changed=../../cmd");
    println!("cargo:rerun-if-changed=../../internal");
    println!("cargo:rerun-if-changed=../../go.mod");
    println!("cargo:rerun-if-changed=../../go.sum");

    let target_os = env::var("CARGO_CFG_TARGET_OS").expect("target os");
    let target_arch = env::var("CARGO_CFG_TARGET_ARCH").expect("target arch");
    let goos = match target_os.as_str() {
        "macos" => "darwin",
        "windows" => "windows",
        "linux" => "linux",
        other => panic!("unsupported desktop target OS: {other}"),
    };
    let goarch = match target_arch.as_str() {
        "aarch64" => "arm64",
        "x86_64" => "amd64",
        other => panic!("unsupported desktop target arch: {other}"),
    };
    let out_dir = PathBuf::from(env::var("OUT_DIR").expect("OUT_DIR"));
    let manifest_dir = PathBuf::from(env::var("CARGO_MANIFEST_DIR").expect("CARGO_MANIFEST_DIR"));
    let sidecar = out_dir.join("levo-sidecar");

    let status = Command::new("go")
        .args([
            "build",
            "-trimpath",
            "-ldflags=-s -w",
            "-o",
            sidecar.to_str().expect("sidecar path"),
            "./cmd/levo",
        ])
        .current_dir(manifest_dir.join("../.."))
        .env("GOOS", goos)
        .env("GOARCH", goarch)
        .env("CGO_ENABLED", "0")
        .status()
        .expect("failed to run go build for the embedded Levo API sidecar");
    assert!(status.success(), "go build for the embedded sidecar failed");

    tauri_build::build()
}
