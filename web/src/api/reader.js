import { apiFetch, getJson, postJson } from "./api";
import { safeStorage } from "../utils/safeStorage";

export const fetchReadMeta = (bookId, { signal } = {}) =>
  getJson(`api/v1/read/${bookId}`, { signal });

export const fetchChapter = (bookId, n, { signal } = {}) =>
  getJson(`api/v1/read/${bookId}/chapter/${n}`, { signal });

export const fetchProgress = (bookId, { signal } = {}) =>
  getJson(`api/v1/read/${bookId}/progress`, { signal });

export const saveProgress = (bookId, chapter, position, progress, locator = "") =>
  postJson(`api/v1/read/${bookId}/progress`, {
    chapter,
    position,
    progress,
    locator,
  });

// Fallback when the server does not store the position (public mode, no login).
export const localProgress = {
  get(bookId) {
    try {
      const raw = safeStorage.getItem(`polka-read-${bookId}`);
      return raw ? JSON.parse(raw) : null;
    } catch {
      return null;
    }
  },
  set(bookId, chapter, position) {
    safeStorage.setItem(
      `polka-read-${bookId}`,
      JSON.stringify({ chapter, position })
    );
  },
};

// Per-user reader preferences on the server (401 in public mode is fine —
// the caller falls back to localStorage).
export const fetchReaderPrefs = ({ signal } = {}) =>
  getJson("api/v1/me/reader-prefs", { signal });

export const saveReaderPrefs = (prefs) =>
  postJson("api/v1/me/reader-prefs", prefs);

// FB2 saves carry a revision and file identity. Conflicts must reach the UI.
export const saveFB2Progress = (bookId, position, revision, digest) =>
  postJson(`api/v1/read/${bookId}/progress`, {
    ...position,
    revision,
    digest,
  });

export const clearProgress = (bookId) =>
  apiFetch(`api/v1/read/${bookId}/progress`, { method: "DELETE" }).then((r) => r.json());

export const setBookFinished = (bookId, finished) =>
  postJson(`api/v1/books/${bookId}/finished`, { finished });

export const fetchReadSearch = (bookId, q, { signal } = {}) =>
  getJson(`api/v1/read/${bookId}/search?q=${encodeURIComponent(q)}`, { signal });

export const fetchBookmarks = (bookId, { signal } = {}) =>
  getJson(`api/v1/read/${bookId}/bookmarks`, { signal }).then((res) => res?.bookmarks ?? []);

export const addBookmark = (bookId, bookmark) =>
  postJson(`api/v1/read/${bookId}/bookmarks`, bookmark).then((res) => res?.bookmark);

export const deleteBookmark = (bookId, id) =>
  apiFetch(`api/v1/read/${bookId}/bookmarks?id=${id}`, { method: "DELETE" }).then((r) => r.json());
