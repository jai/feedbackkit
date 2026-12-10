import assert from "node:assert/strict";
import { test } from "node:test";

import {
  applyTitleWrite,
  parseTitleIntent,
  TITLE_OWNERS,
  TITLE_TRANSITIONS,
  TITLE_WRITES,
  titleOwnerOf,
  type TitleOwner,
  type TitleState,
  type TitleWrite,
} from "../../src/title-owner.ts";

/** The rules, said once more on their own, to check the table against: every pair is decided here independently. */
function expected(owner: TitleOwner, write: TitleWrite): TitleOwner | null {
  if (write === "user_rename" || write === "agent_rename_by_user_request") {
    return "user"; // the sender's own name always takes
  }
  if (owner === "user") {
    return null; // no agent write overrides the sender
  }
  if (write === "agent_set") {
    return owner === "unset" ? "agent" : null; // set once
  }
  return "agent"; // an explicit agent rename over an agent's or no name
}

test("the table decides every (owner, write) pair, as the rules say", () => {
  assert.deepEqual(Object.keys(TITLE_TRANSITIONS).sort(), [...TITLE_OWNERS].sort());
  for (const owner of TITLE_OWNERS) {
    assert.deepEqual(Object.keys(TITLE_TRANSITIONS[owner]).sort(), [...TITLE_WRITES].sort());
    for (const write of TITLE_WRITES) {
      assert.equal(TITLE_TRANSITIONS[owner][write], expected(owner, write), `${owner} × ${write}`);
    }
  }
});

test("applyTitleWrite: a refused or empty write keeps title and owner; an accepted one takes both", () => {
  for (const owner of TITLE_OWNERS) {
    for (const write of TITLE_WRITES) {
      for (const title of ["New name", "", "   "]) {
        const before: TitleState = { title: "Old name", owner };
        const after = applyTitleWrite(before, write, title);
        const next = TITLE_TRANSITIONS[owner][write];
        if (next === null || title.trim() === "") {
          assert.deepEqual(after, { ...before, accepted: false }, `${owner} × ${write} × ${JSON.stringify(title)}`);
        } else {
          assert.deepEqual(after, { title, owner: next, accepted: true });
        }
      }
    }
  }
});

/** A small seeded generator, so a failing sequence can be replayed. */
function prng(seed: number): () => number {
  let state = seed >>> 0;
  return () => {
    state = (state * 1664525 + 1013904223) >>> 0;
    return state / 2 ** 32;
  };
}

test("property: over random write sequences, only the sender (or a request from them) moves a name they set", () => {
  for (let seed = 1; seed <= 500; seed++) {
    const random = prng(seed);
    let state: TitleState = { title: "first message", owner: "unset" };
    let senderName: string | null = null;
    let agentNamedOnce = false;
    for (let step = 0; step < 40; step++) {
      const write = TITLE_WRITES[Math.floor(random() * TITLE_WRITES.length)];
      const title = `t${seed}-${step}`;
      const before = state;
      const after = applyTitleWrite(state, write, title);
      state = { title: after.title, owner: after.owner };
      if (write === "user_rename" || write === "agent_rename_by_user_request") {
        senderName = title;
      }
      if (senderName !== null) {
        assert.equal(state.title, senderName, `seed ${seed} step ${step}: the sender's name holds`);
        assert.equal(state.owner, "user");
      }
      if (write === "agent_set") {
        // An ordinary agent title takes only while the chat is unnamed, and only once.
        assert.equal(after.accepted, before.owner === "unset", `seed ${seed} step ${step}`);
        if (after.accepted) {
          assert.equal(agentNamedOnce, false);
          agentNamedOnce = true;
        }
      }
      // Once named, never unnamed again.
      if (before.owner !== "unset") {
        assert.notEqual(state.owner, "unset");
      }
    }
  }
});

test("titleOwnerOf reads unknown stored values as set, never as unset", () => {
  for (const owner of TITLE_OWNERS) {
    assert.equal(titleOwnerOf(owner), owner);
  }
  for (const odd of [undefined, null, "", "jai", 1]) {
    assert.equal(titleOwnerOf(odd), "agent");
  }
});

test("parseTitleIntent: absent is an ordinary title; a sender's own rename can't come from the runner", () => {
  assert.equal(parseTitleIntent({}), "agent_set");
  assert.equal(parseTitleIntent(null), "agent_set");
  assert.equal(parseTitleIntent({ title_intent: "set" }), "agent_set");
  assert.equal(parseTitleIntent({ title_intent: "rename" }), "agent_rename");
  assert.equal(parseTitleIntent({ title_intent: "rename_by_user_request" }), "agent_rename_by_user_request");
  for (const odd of ["user_rename", "user", "force", 1, true]) {
    assert.equal(parseTitleIntent({ title_intent: odd }), null);
  }
});
