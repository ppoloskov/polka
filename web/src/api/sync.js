import { apiFetch, getJson, postJson } from "./api";

export const fetchSyncInfo = ({ signal } = {}) => getJson("api/v1/sync/info", { signal });

export const fetchSyncConfig = ({ signal } = {}) => getJson("api/v1/sync/config", { signal });

export const saveSyncConfig = (cfg) => postJson("api/v1/sync/config", cfg);

export const disconnectSync = () => postJson("api/v1/sync/disconnect", {});

export const syncNow = () => apiFetch("api/v1/sync/now", { method: "POST" });

export const fetchOfflineBooks = ({ signal } = {}) => getJson("api/v1/offline", { signal });

export const fetchOfflineStatus = (bookId, { signal } = {}) =>
  getJson(`api/v1/offline/${bookId}`, { signal });

export const makeOffline = (bookId) =>
  apiFetch(`api/v1/offline/${bookId}`, { method: "POST" });

export const removeOffline = (bookId) =>
  apiFetch(`api/v1/offline/${bookId}/delete`, { method: "POST" });
