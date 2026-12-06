import { postJson } from "./api";

export const rateBook = (bookId, rating) =>
  postJson(`api/v1/books/${bookId}/rating`, { rating });
