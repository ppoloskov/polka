import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import LoginPage from "./LoginPage";

vi.mock("../api/auth", () => ({ login: vi.fn() }));

describe("LoginPage OIDC & local login modes", () => {
  it("renders OIDC button alongside local form when both enabled", () => {
    render(
      <LoginPage
        onLogin={() => {}}
        authProviders={{
          localLogin: true,
          oidc: { enabled: true, name: "Authelia", loginUrl: "/auth/oidc/login" },
        }}
      />
    );
    const link = screen.getByRole("link", { name: /Authelia/i });
    expect(link).toHaveAttribute("href", "/auth/oidc/login");
    expect(screen.getByRole("button", { name: /Sign in|Войти/i })).toBeInTheDocument();
  });

  it("hides password form when localLogin is false", () => {
    render(
      <LoginPage
        onLogin={() => {}}
        authProviders={{
          localLogin: false,
          oidc: { enabled: true, name: "Dex", loginUrl: "/auth/oidc/login" },
        }}
      />
    );
    expect(screen.getByRole("link", { name: /Dex/i })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Sign in|Войти/i })).toBeNull();
  });
});
