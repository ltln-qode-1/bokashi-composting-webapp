import type { ReactNode } from "react";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/tracking", () => ({ track: vi.fn(), trackRecommendation: vi.fn() }));
vi.mock("next/link", () => ({
  default: ({ href, children, ...rest }: { href: string; children: ReactNode }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
}));

const { trackRecommendation } = await import("@/lib/tracking");
const { RecommendationSlate, __resetSlateForTests } = await import("./RecommendationSlate");

const slate = (arm: string, items: [string, string][]) => ({
  basis: "personalised",
  consent: { personalisation: true },
  arm,
  reasonCode: "ok",
  items: items.map(([contentType, contentId], i) => ({
    contentType,
    contentId,
    contentVersion: 1,
    slotRank: i + 1,
    reasonCode: "r",
  })),
});

const json = (body: unknown, status = 200) =>
  ({
    ok: status < 400,
    status,
    headers: new Headers({ "Content-Type": "application/json" }),
    json: async () => body,
  }) as Response;

let fetchMock: ReturnType<typeof vi.fn>;

beforeEach(() => {
  __resetSlateForTests();
  vi.mocked(trackRecommendation).mockClear();
  fetchMock = vi.fn();
  vi.stubGlobal("fetch", fetchMock);
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("RecommendationSlate", () => {
  it("logs one shown per item keyed by recId, and a click", async () => {
    fetchMock.mockResolvedValue(
      json(
        slate("control", [
          ["faq", "smell"],
          ["tutorial", "2"],
        ]),
      ),
    );
    render(<RecommendationSlate />);
    const link = await screen.findByTestId("recommendation-faq:smell:v1");
    expect(screen.getByTestId("recommendation-tutorial:2:v1")).toBeTruthy();
    expect(trackRecommendation).toHaveBeenCalledTimes(2);
    expect(trackRecommendation).toHaveBeenCalledWith(
      "recommendation_shown",
      expect.objectContaining({ recId: "faq:smell:v1", slotRank: 1 }),
    );
    fireEvent.click(link);
    expect(trackRecommendation).toHaveBeenLastCalledWith(
      "recommendation_clicked",
      expect.objectContaining({ recId: "faq:smell:v1" }),
    );
  });

  it("renders nothing and logs nothing for a holdout slate", async () => {
    fetchMock.mockResolvedValue(json(slate("holdout", [["faq", "smell"]])));
    const { container } = render(<RecommendationSlate />);
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    expect(container.innerHTML).toBe("");
    expect(trackRecommendation).not.toHaveBeenCalled();
  });

  it("shows the static list on 503 with no slate, without logging shown", async () => {
    fetchMock.mockResolvedValue(json({ error: "down" }, 503));
    render(<RecommendationSlate />);
    expect(await screen.findByTestId("recommendation-slate")).toBeTruthy();
    expect(screen.getByTestId("recommendation-faq:smell:v1")).toBeTruthy();
    expect(trackRecommendation).not.toHaveBeenCalled();
  });

  it("keeps the last slate on a later 503", async () => {
    fetchMock.mockResolvedValueOnce(json(slate("control", [["faq", "mold"]])));
    const first = render(<RecommendationSlate />);
    await screen.findByTestId("recommendation-faq:mold:v1");
    first.unmount();
    fetchMock.mockResolvedValueOnce(json({ error: "down" }, 503));
    render(<RecommendationSlate />);
    expect(screen.getByTestId("recommendation-faq:mold:v1")).toBeTruthy();
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2));
    expect(screen.queryByTestId("recommendation-faq:smell:v1")).toBeNull();
  });
});
