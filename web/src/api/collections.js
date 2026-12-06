import { apiFetch, getJson } from "./api";

export const fetchCollections = ({ signal } = {}) => getJson("api/v1/collections", { signal });

export const fetchCollection = (slug, { signal } = {}) =>
  getJson(`api/v1/collections/${encodeURIComponent(slug)}`, { signal });

export const importCollection = (file) => {
  const fd = new FormData();
  fd.append("file", file);
  return apiFetch("admin/collections/import", { method: "POST", body: fd });
};

export const rematchCollection = (slug) =>
  apiFetch(`admin/collections/${encodeURIComponent(slug)}/match`, { method: "POST" });

export const deleteCollection = (slug) =>
  apiFetch(`admin/collections/${encodeURIComponent(slug)}/delete`, { method: "POST" });

export const syncCollectionSource = (id) =>
  apiFetch(`admin/collections/sources/${encodeURIComponent(id)}/sync`, { method: "POST" });
