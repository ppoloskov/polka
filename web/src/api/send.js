import { getJson, postJson } from "./api";

export const fetchReaderEmail = ({ signal } = {}) =>
  getJson("api/v1/me/reader-email", { signal });

export const setReaderEmail = (email) =>
  postJson("api/v1/me/reader-email", { email });

export const sendBook = (bookId) =>
  postJson(`api/v1/books/${bookId}/send`, {});
