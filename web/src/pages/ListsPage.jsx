import { t } from "../i18n";
import { useState } from "react";
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import BookCard from "../components/BookCard";
import { createList, deleteList, fetchListBooks, fetchLists, removeFromList, renameList } from "../api/lists";
import "./ListsPage.css";

const ListsPage = () => {
  const qc = useQueryClient();
  const [selectedId, setSelectedId] = useState(null);
  const [newName, setNewName] = useState("");

  const listsQuery = useQuery({ queryKey: ["lists"], queryFn: ({ signal }) => fetchLists({ signal }) });
  const lists = listsQuery.data?.lists ?? [];
  const activeId = lists.some((l) => l.id === selectedId) ? selectedId : (lists[0]?.id ?? null);
  const active = lists.find((l) => l.id === activeId);

  const booksQuery = useInfiniteQuery({
    queryKey: ["listBooks", activeId],
    enabled: Boolean(activeId),
    initialPageParam: 0,
    queryFn: ({ pageParam, signal }) => fetchListBooks(activeId, { offset: pageParam, signal }),
    getNextPageParam: (last) => (last?.hasMore ? Number(last.nextOffset ?? 0) : undefined),
  });
  const books = booksQuery.data?.pages.flatMap((p) => p?.titlesList ?? []) ?? [];

  const invalidate = () => {
    qc.invalidateQueries({ queryKey: ["lists"] });
    qc.invalidateQueries({ queryKey: ["listBooks", activeId] });
  };

  const createMut = useMutation({
    mutationFn: (name) => createList(name),
    onSuccess: (res) => { setNewName(""); setSelectedId(res.list.id); invalidate(); },
    onError: (err) => alert(err.status === 409 ? t("lists.nameTaken") : t("lists.createFail")),
  });
  const renameMut = useMutation({
    mutationFn: (name) => renameList(activeId, name),
    onSuccess: invalidate,
    onError: (err) => alert(err.status === 409 ? t("lists.nameTaken") : t("lists.renameFail")),
  });
  const deleteMut = useMutation({
    mutationFn: () => deleteList(activeId),
    onSuccess: () => { setSelectedId(null); invalidate(); },
    onError: () => alert(t("lists.deleteFail")),
  });
  const removeBookMut = useMutation({
    mutationFn: (bookId) => removeFromList(activeId, bookId),
    onSuccess: invalidate,
  });

  const submitNew = (e) => {
    e.preventDefault();
    const name = newName.trim();
    if (name && !createMut.isPending) createMut.mutate(name);
  };

  return (
    <div className="container my-6">
      <h1 className="text-2xl font-bold mb-4">{t("lists.title")}</h1>
      {listsQuery.isLoading && <div>{t("loading")}</div>}

      {!listsQuery.isLoading && (
        <>
          <div className="flex flex-wrap items-center gap-2 mb-5">
            {lists.map((l) => (
              <button
                key={l.id}
                type="button"
                className={`btn ${l.id === activeId ? "btn-primary" : "btn-ghost"}`}
                onClick={() => setSelectedId(l.id)}
              >
                {l.name} <span className="opacity-70">{l.books}</span>
              </button>
            ))}
            <form className="flex gap-2 ml-auto" onSubmit={submitNew}>
              <input className="px-3 py-1.5 rounded-full border border-[var(--border)] bg-[var(--bg-card)] text-sm" type="text" placeholder={t("lists.new")} value={newName} onChange={(e) => setNewName(e.target.value)} />
              <button type="submit" className="btn btn-primary" disabled={!newName.trim() || createMut.isPending}>{t("lists.create")}</button>
            </form>
          </div>

          {active && !active.builtin && (
            <div className="flex gap-4 mb-4 text-sm">
              <button type="button" className="btn btn-link" onClick={() => { const n = prompt(t("lists.renamePrompt"), active.name); if (n && n !== active.name) renameMut.mutate(n); }}>{t("lists.rename")}</button>
              <button type="button" className="btn btn-link text-[var(--danger)]" onClick={() => confirm(t("lists.deleteConfirm", { name: active.name })) && deleteMut.mutate()}>{t("lists.delete")}</button>
            </div>
          )}

          {booksQuery.isLoading && <div>{t("loading")}</div>}
          {!booksQuery.isLoading && active && books.length === 0 && <div className="text-[var(--fg-muted)]">{t("lists.empty")}</div>}

          {!booksQuery.isLoading && books.length > 0 && (
            <>
              <div className="booklist-page__grid">
                {books.map((b) => (
                  <div className="flex flex-col gap-1" key={b.BookID}>
                    <BookCard book={b} />
                    <button type="button" className="btn btn-link text-xs self-start" onClick={() => removeBookMut.mutate(b.BookID)}>{t("lists.remove")}</button>
                  </div>
                ))}
              </div>
              {booksQuery.hasNextPage && (
                <div className="mt-6 text-center">
                  <button type="button" className="btn btn-primary" disabled={booksQuery.isFetchingNextPage} onClick={() => booksQuery.fetchNextPage()}>{t("lists.more")}</button>
                </div>
              )}
            </>
          )}
        </>
      )}
    </div>
  );
};

export default ListsPage;
