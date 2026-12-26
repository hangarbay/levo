import { afterEach, describe, expect, it } from "vitest";
import { desktopBootstrap } from "./bootstrap";

describe("desktopBootstrap", () => {
  it("reads the token from the hash with the page origin", () => {
    expect(
      desktopBootstrap({ origin: "http://127.0.0.1:8787", hash: "#token=abc123" }),
    ).toEqual({ baseUrl: "http://127.0.0.1:8787", token: "abc123" });
  });

  it("supports an explicit server override and trailing slash trimming", () => {
    expect(
      desktopBootstrap({
        origin: "http://127.0.0.1:5173",
        hash: "#token=tok&server=http://127.0.0.1:8787/",
      }),
    ).toEqual({ baseUrl: "http://127.0.0.1:8787", token: "tok" });
  });

  it("returns null without a token hash", () => {
    expect(desktopBootstrap({ origin: "http://127.0.0.1:8787", hash: "" })).toBeNull();
    expect(desktopBootstrap({ origin: "http://127.0.0.1:8787", hash: "#other=1" })).toBeNull();
  });
});

describe("desktopBootstrap injected global", () => {
  afterEach(() => {
    delete window.__LEVO_BOOTSTRAP__;
  });
  it("prefers the server-injected bootstrap over the URL fragment", () => {
    window.__LEVO_BOOTSTRAP__ = { baseUrl: "http://127.0.0.1:18787", token: "injected" };
    expect(desktopBootstrap({ origin: "http://127.0.0.1:5173", hash: "#token=hash" })).toEqual({
      baseUrl: "http://127.0.0.1:18787",
      token: "injected",
    });
  });
});
