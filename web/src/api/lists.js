import { getJson, postJson } from "./api";

export const fetchLists = ({ signal } = {}) => getJson("api/v1/lists", { signal });

export const createList = (name) => postJson("api/v1/lists", { name });

export const renameList = (id, name) => postJson(`api/v1/lists/${id}`, { name });

export const deleteList = (id) => postJson(`api/v1/lists/${id}/delete`, {});

export const fetchListBooks = (id, { limit, offset, signal } = {}) => {
  const qs = new URLSearchParams();
  if (limit) qs.set("limit", limit);
  if (offset) qs.set("offset", offset);
  const tail = qs.toString() ? `?${qs}` : "";
  return getJson(`api/v1/lists/${id}/books${tail}`, { signal });
};

export const addToList = (listId, bookId) =>
  postJson(`api/v1/lists/${listId}/books`, { bookId });

export const removeFromList = (listId, bookId) =>
  postJson(`api/v1/lists/${listId}/books/remove`, { bookId });

export const toggleWishlist = (bookId, add) =>
  postJson(`api/v1/books/${bookId}/wishlist`, { add });
