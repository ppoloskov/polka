import { t } from "../i18n";
import { useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { addToList, createList, fetchLists, removeFromList } from "../api/lists";
import "./ListsMenu.css";

// "Add to list" dropdown: toggle the book in any list,
// or create a new list right from the menu.
const ListsMenu = ({ bookId, memberIds, onChange }) => {
  const queryClient = useQueryClient();
  const [open, setOpen] = useState(false);
  const [newName, setNewName] = useState("");
  const rootRef = useRef(null);

  const listsQuery = useQuery({
    queryKey: ["lists"],
    queryFn: ({ signal }) => fetchLists({ signal }),
    enabled: open,
  });

  useEffect(() => {
    if (!open) return undefined;
    const onDocClick = (e) => {
      if (!rootRef.current?.contains(e.target)) setOpen(false);
    };
    document.addEventListener("mousedown", onDocClick);
    return () => document.removeEventListener("mousedown", onDocClick);
  }, [open]);

  const toggleMutation = useMutation({
    mutationFn: ({ listId, inList }) =>
      inList ? removeFromList(listId, bookId) : addToList(listId, bookId),
    onSuccess: (_res, { listId, inList }) => {
      onChange(listId, !inList);
      queryClient.invalidateQueries({ queryKey: ["lists"] });
      queryClient.invalidateQueries({ queryKey: ["listBooks", listId] });
    },
  });

  const createMutation = useMutation({
    mutationFn: async (name) => {
      const res = await createList(name);
      queryClient.setQueryData(["lists"], (old) => ({
        ...(old ?? {}),
        lists: [...(old?.lists ?? []), res.list],
      }));
      setNewName("");
      try {
        await addToList(res.list.id, bookId);
        return { list: res.list, added: true };
      } catch {
        return { list: res.list, added: false };
      }
    },
    onSuccess: ({ list, added }) => {
      queryClient.invalidateQueries({ queryKey: ["lists"] });
      if (added) {
        onChange(list.id, true);
      } else {
        alert(t("lists.loadFail"));
      }
    },
    onError: (err) => {
      alert(err.status === 409 ? t("lists.nameTaken") : t("lists.createFail"));
    },
  });

  const lists = listsQuery.isError ? [] : (listsQuery.data?.lists ?? null);
  const member = new Set(memberIds ?? []);
  const busy = toggleMutation.isPending || createMutation.isPending;

  const toggle = (list) => {
    if (busy) return;
    toggleMutation.mutate({ listId: list.id, inList: member.has(list.id) });
  };

  const submitNew = (e) => {
    e.preventDefault();
    const name = newName.trim();
    if (!name || busy) return;
    createMutation.mutate(name);
  };

  return (
    <div className="lists-menu" ref={rootRef}>
      <button type="button" className="btn btn-ghost" onClick={() => setOpen((v) => !v)}>
        {t("lists.inList")} {member.size > 0 ? `(${member.size})` : "+"}
      </button>

      {open && (
        <div className="lists-menu__pop">
          {listsQuery.isPending && !lists && <div className="lists-menu__hint">{t("loading")}</div>}
          {lists?.map((l) => (
            <button
              key={l.id}
              type="button"
              className="lists-menu__item"
              onClick={() => toggle(l)}
              disabled={busy}
            >
              <span className={`lists-menu__check ${member.has(l.id) ? "is-on" : ""}`}>✓</span>
              {l.name}
            </button>
          ))}
          {lists?.length === 0 && <div className="lists-menu__hint">{t("lists.none")}</div>}
          <form className="lists-menu__new" onSubmit={submitNew}>
            <input
              type="text"
              placeholder={t("lists.new")}
              value={newName}
              onChange={(e) => setNewName(e.target.value)}
            />
            <button type="submit" className="btn btn-primary" disabled={!newName.trim() || busy}>
              +
            </button>
          </form>
        </div>
      )}
    </div>
  );
};

export default ListsMenu;
