import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import BookListPage from "./BookListPage";

vi.mock("../api/fetchBooks", () => ({
  fetchAuthorBooks: vi.fn(),
  fetchSeriesBooks: vi.fn(),
  fetchShelfBooks: vi.fn(),
}));
import { fetchAuthorBooks } from "../api/fetchBooks";

describe("BookListPage safety", () => {
  it("groups books safely when SeriesTitle matches Object.prototype keys", async () => {
    fetchAuthorBooks.mockResolvedValue({
      title: "Test Author",
      titlesList: [
        { BookID: 1, Title: "Book A", SeriesTitle: "constructor", Lang: "en", AuthorsNames: "Test Author", AuthorIDs: [1] },
        { BookID: 2, Title: "Book B", SeriesTitle: "toString", Lang: "en", AuthorsNames: "Test Author", AuthorIDs: [1] },
      ],
    });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={["/author/1"]}>
          <Routes>
            <Route path="/author/:authorId" element={<BookListPage kind="author" />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );
    expect(await screen.findByText("Book A")).toBeInTheDocument();
    expect(screen.getByText("Book B")).toBeInTheDocument();
  });
});
