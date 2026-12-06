import "@testing-library/jest-dom/vitest";
import { configure } from "@testing-library/react";

// waitFor/findBy default to 1s, which slow CI runners overrun.
configure({ asyncUtilTimeout: 8000 });
import { afterEach } from "vitest";
import { cleanup } from "@testing-library/react";

// jsdom has no ResizeObserver; Shelf uses it to toggle the scroll arrows.
class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver = globalThis.ResizeObserver ?? ResizeObserverStub;
Element.prototype.scrollBy = Element.prototype.scrollBy ?? function () {};

// Node 26 exposes an experimental globalThis.localStorage accessor that returns undefined
// without --localstorage-file, shadowing jsdom's localStorage in Vitest.
if (typeof window !== "undefined" && typeof globalThis.localStorage === "undefined") {
  const store = new Map();
  const memStorage = {
    get length() {
      return store.size;
    },
    clear() {
      store.clear();
    },
    getItem(k) {
      return store.has(String(k)) ? store.get(String(k)) : null;
    },
    key(i) {
      return Array.from(store.keys())[i] ?? null;
    },
    removeItem(k) {
      store.delete(String(k));
    },
    setItem(k, v) {
      store.set(String(k), String(v));
    },
  };
  Object.defineProperty(globalThis, "localStorage", {
    value: window.localStorage ?? memStorage,
    configurable: true,
    writable: true,
  });
}

afterEach(() => cleanup());
