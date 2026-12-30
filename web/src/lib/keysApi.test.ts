import { fetchKeys, keyNames, totals, usageQuery, type ApiKey } from "./keysApi";
import type { Series } from "./metricsApi";

const answer = (body: unknown, status = 200) => async () => new Response(JSON.stringify(body), { status });
const key = (id: number, name: string): ApiKey => ({ id, name, created_at: "2026-12-01T00:00:00Z", last_used_at: null, revoked_at: null });
const series = (key_id: string, ...values: (number | null)[]): Series => ({ metric: "m", tags: { key_id }, points: values.map((v, i) => [i * 1000, v]) });

describe("fetchKeys", () => {
  it("returns the keys", async () => {
    expect(await fetchKeys(answer({ keys: [key(1, "agent")] }))).toEqual([key(1, "agent")]);
  });

  it("refuses a body that is not a key list", async () => {
    for (const body of [null, {}, { keys: null }, { keys: [{ id: "1", name: "x", created_at: "" }] }])
      await expect(fetchKeys(answer(body))).rejects.toThrow("unexpected /api/v1/keys");
  });
});

describe("totals", () => {
  it("adds up each key's buckets, skipping empty ones", () => {
    expect(totals([series("1", 2, null, 3), series("2", 0, 0)])).toEqual(new Map([[1, 5], [2, 0]]));
  });

  it("leaves out a key with no points: nothing recorded is not zero", () => {
    expect(totals([series("1"), series("2", null, null)]).size).toBe(0);
  });

  it("leaves out a series that names no key", () => {
    expect(totals([{ metric: "m", tags: {}, points: [[0, 1]] }]).size).toBe(0);
  });
});

it("names a key, adding the id where the name does not identify it", () => {
  const name = keyNames([key(1, "agent"), key(2, "ci"), key(3, "ci")]);
  expect(["1", "2", "3", "9"].map(name)).toEqual(["agent", "ci (2)", "ci (3)", "key 9"]);
});

it("asks for whole counts per key", () => {
  expect(usageQuery("log_bytes")).toBe("sum:ozy.intake.key.log_bytes{*} by {key_id}.as_count()");
});
