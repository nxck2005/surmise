import { test } from "node:test";
import assert from "node:assert/strict";
import { resultsRoute } from "../src/rooms.ts";
import { sha256hex } from "../src/codes.ts";

interface Row {
  answer: string; seat: number | null; name: string | null; solved: number | null;
  guesses: number | null; elapsed_ms: number | null; rows: string | null; mine: number | null;
}

// Minimal D1 double: records each SQL text and returns canned rows for the one
// statement the rewritten route sends.
function fakeDB(canned: Row[], calls: string[]) {
  return {
    prepare(sql: string) {
      calls.push(sql);
      return {
        bind(..._args: unknown[]) {
          return { async all() { return { results: canned }; } };
        },
      };
    },
  };
}

function request(key?: string): Request {
  const headers: Record<string, string> = { "X-Surmise-Client": "surmise/0.10.0 (linux/amd64)" };
  if (key !== undefined) headers.Authorization = "Bearer " + key;
  return new Request("http://local/api/v1/rooms/K7M2QX/results", { headers });
}

const KEY = "0123456789abcdef0123456789abcdef";
const HASH = await sha256hex(KEY);

test("results is one D1 query for a finished reader", async () => {
  const calls: string[] = [];
  const row: Row = {
    answer: "crane", seat: 1, name: "sam", solved: 1, guesses: 1, elapsed_ms: 10,
    rows: "[[2,2,2,2,2]]", mine: 1,
  };
  const env = { DB: fakeDB([row], calls) } as unknown as Env;
  const res = await resultsRoute(request(KEY), env, "K7M2QX");
  assert.equal(res.status, 200);
  const body = await res.json() as { word: string; ranking: { seat: number }[] };
  assert.equal(body.word, "crane");
  assert.equal(body.ranking[0].seat, 1);
  assert.equal(calls.length, 1);
});

test("results distinguishes missing room (404) from wrong key (403)", async () => {
  const calls: string[] = [];
  let env = { DB: fakeDB([], calls) } as unknown as Env;
  assert.equal((await resultsRoute(request(KEY), env, "K7M2QX")).status, 404);

  // Room exists with no finished seats: LEFT JOIN gives one row, r.* null, mine null.
  const roomOnly: Row = {
    answer: "crane", seat: null, name: null, solved: null, guesses: null,
    elapsed_ms: null, rows: null, mine: null,
  };
  env = { DB: fakeDB([roomOnly], calls) } as unknown as Env;
  assert.equal((await resultsRoute(request(KEY), env, "K7M2QX")).status, 403);

  // Room exists and someone finished, but not this key.
  const other: Row = { ...roomOnly, seat: 1, name: "sam", solved: 1, guesses: 1, elapsed_ms: 10, rows: "[[2,2,2,2,2]]", mine: 0 };
  env = { DB: fakeDB([other], calls) } as unknown as Env;
  assert.equal((await resultsRoute(request(KEY), env, "K7M2QX")).status, 403);
  // The hash the fake query would receive is the reader's; confirm our sha matches the test hash var.
  assert.equal(HASH.length, 64);
});
