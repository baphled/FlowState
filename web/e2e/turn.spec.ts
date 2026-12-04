import { existsSync } from 'node:fs';
import { expect, test } from '@playwright/test';
import { alive, launch, withStack, type Stack } from './fixture/launcher';
import { COMPLETIONS_PATH, FAILURE, REPLY_TEXT } from './fixture/fake-provider';

// Flow specs drive the real `flowstate serve` over HTTP against the loopback fake provider.
// Every test launches its own stack (fresh database, fresh binary) and withStack always stops it.

const newSession = async (
  request: import('@playwright/test').APIRequestContext,
  stack: Stack,
): Promise<string> => {
  const created = await request.post(`${stack.serverURL}/sessions`, {
    data: { provider: 'z.ai', model: 'glm-5.3', task: 'greet' },
  });
  expect(created.status()).toBe(200);
  return ((await created.json()) as { id: string }).id;
};

test('a successful turn returns the fixed ordered events and makes no forbidden call', async ({
  request,
}) => {
  await withStack('success', async (stack) => {
    const id = await newSession(request, stack);
    const run = await request.post(`${stack.serverURL}/sessions/${id}/run`, {
      data: {},
    });
    expect(run.status()).toBe(200);
    const events = (await run.json()) as { seq: number; type: string }[];
    expect(events.map((e) => e.seq)).toEqual([0, 1, 2, 3, 4, 5, 6, 7]);
    expect(events.map((e) => e.type)).toEqual([
      'turn.start',
      'hooks.loaded',
      'user.message',
      'assistant.delta',
      'assistant.delta',
      'assistant.delta',
      'assistant.message',
      'turn.end',
    ]);
    expect(JSON.stringify(events)).toContain(REPLY_TEXT);
    expect(stack.provider.requests()).toBe(1);
    expect(stack.provider.forbiddenCalls()).toBe(0);
  });
});

test('a failed turn surfaces the fixed provider failure and makes no forbidden call', async ({
  request,
}) => {
  await withStack('failure', async (stack) => {
    const id = await newSession(request, stack);
    const run = await request.post(`${stack.serverURL}/sessions/${id}/run`, {
      data: {},
    });
    expect(run.status()).toBe(FAILURE.status);
    expect(await run.text()).toContain('provider');
    expect(stack.provider.requests()).toBeGreaterThan(0);
    expect(stack.provider.forbiddenCalls()).toBe(0);
  });
});

test('the provider is loopback only and counts an unauthorised call as forbidden', async ({
  request,
}) => {
  await withStack('success', async (stack) => {
    expect(new URL(stack.provider.baseURL).hostname).toBe('127.0.0.1');
    const bad = await request.post(
      `${stack.provider.baseURL}${COMPLETIONS_PATH}`,
      {
        headers: { Authorization: 'Bearer not-the-dummy-key' },
        data: {},
      },
    );
    expect(bad.status()).toBe(403);
    expect(stack.provider.forbiddenCalls()).toBe(1);
  });
});

test('stop kills the binary and removes the database, and a missing binary fails the launch', async () => {
  const stack = await launch({ mode: 'success' });
  expect(alive(stack.pid)).toBe(true);
  await stack.stop();
  expect(alive(stack.pid)).toBe(false);
  expect(existsSync(stack.dbPath)).toBe(false);
  await expect(
    launch({ mode: 'success', binary: '/nonexistent/flowstate' }),
  ).rejects.toThrow(/binary not found/);
});

test('each test gets its own database and server', async () => {
  await withStack('success', async (first) => {
    await withStack('success', async (second) => {
      expect(second.dbPath).not.toBe(first.dbPath);
      expect(second.serverURL).not.toBe(first.serverURL);
    });
  });
});
