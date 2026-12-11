import { expect, test, type APIRequestContext } from '@playwright/test';
import { withStack, type Stack } from './fixture/launcher';

// W9: conversational follow-up through the console the REAL built binary serves, in Chromium
// against the loopback fake provider. The first turn runs through the API; the follow-up is sent
// from the page. Assertions are requests, API-listed events, attributes and roles, never prose.

interface Event {
  seq: number;
  type: string;
  payload: { follow_up?: boolean };
}

/** Creates a session and runs its first turn to `completed`; returns its id. */
async function completedSession(
  request: APIRequestContext,
  stack: Stack,
): Promise<string> {
  const created = await request.post(`${stack.serverURL}/sessions`, {
    data: { provider: 'z.ai', model: 'glm-5.3', task: 'greet' },
  });
  expect(created.status()).toBe(200);
  const id = ((await created.json()) as { id: string }).id;
  const run = await request.post(`${stack.serverURL}/sessions/${id}/run`, {
    data: {},
  });
  expect(run.status()).toBe(200);
  return id;
}

/** The session's whole event log from the API. */
async function eventsOf(
  request: APIRequestContext,
  stack: Stack,
  id: string,
): Promise<Event[]> {
  const listed = await request.get(
    `${stack.serverURL}/sessions/${id}/events?after=-1`,
  );
  expect(listed.status()).toBe(200);
  return (await listed.json()) as Event[];
}

test('a follow-up continues a completed session, once, with no repeated event', async ({
  page,
  request,
}) => {
  await withStack('success', async (stack) => {
    const id = await completedSession(request, stack);
    const posts: string[] = [];
    page.on('request', (req) => {
      if (req.method() === 'POST' && req.url().endsWith(`/sessions/${id}/jobs`))
        posts.push(req.url());
    });

    await page.goto(`${stack.serverURL}/ui/sessions/${id}`);
    const status = page.locator('[data-field="status"]');
    await expect(status).toHaveText('completed');
    const run = page.getByRole('button', { name: 'Run', exact: true });
    await expect(run).toBeDisabled();

    await page.getByLabel('Message (optional)').fill('and then?');
    await expect(run).toBeEnabled();
    await run.dblclick();

    await expect
      .poll(async () => {
        const log = await eventsOf(request, stack, id);
        return log.filter((e) => e.type === 'turn.end').length;
      })
      .toBe(2);
    await expect(status).toHaveText('completed');
    await expect(page.getByRole('alert')).toHaveCount(0);

    const log = await eventsOf(request, stack, id);
    const seqs = log.map((e) => e.seq);
    expect(new Set(seqs).size).toBe(seqs.length);
    const followUps = log.filter(
      (e) => e.type === 'user.message' && e.payload.follow_up === true,
    );
    expect(followUps).toHaveLength(1);
    expect(posts).toHaveLength(1);

    // The stream resumed: the page's timeline holds the new turn's last event (scrolled into view).
    const last = Math.max(...seqs);
    await page
      .locator('.event-timeline')
      .evaluate((el) => el.scrollTo({ top: el.scrollHeight }));
    await expect(page.locator(`[data-seq="${last}"]`)).toHaveCount(1);

    const rows = await page
      .locator('.event-timeline__row')
      .evaluateAll((els) => els.map((el) => el.getAttribute('data-seq')));
    expect(new Set(rows).size).toBe(rows.length);
    expect(stack.provider.forbiddenCalls()).toBe(0);
  });
});
