import { apiFetch, buildUrl, getJson, postJson } from "./api";

export const uploadBooks = (files, { force = false } = {}) => {
  const fd = new FormData();
  for (const f of files) fd.append("files", f);
  if (force) fd.append("force", "1");
  return apiFetch("admin/books/upload", { method: "POST", body: fd });
};

export const deleteBook = (id) =>
  apiFetch(`admin/books/${id}/delete`, { method: "POST" });

export const restoreBook = (id) =>
  apiFetch(`admin/books/${id}/restore`, { method: "POST" });

export const importInpx = ({ file, path, replace } = {}) => {
  const fd = new FormData();
  if (file) fd.append("file", file);
  if (path) fd.append("path", path);
  if (replace) fd.append("replace", "1");
  return apiFetch("admin/import/inpx", { method: "POST", body: fd });
};

export const importStatus = ({ signal } = {}) =>
  getJson("admin/import/status", { signal });

export const exportUrl = (ids) => buildUrl(`Images/export?ids=${ids.join(",")}`);

export const fetchSettings = ({ signal } = {}) =>
  getJson("admin/settings", { signal });

export const testSmtp = () =>
  apiFetch("admin/smtp/test", { method: "POST" });

export const saveSettings = (settings) => postJson("admin/settings", settings);
