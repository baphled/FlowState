import { expect, test, type APIRequestContext } from '@playwright/test';
import { withStack, type Stack } from './fixture/launcher';

// W4b.2: a run survives a page reload and an explicit cancel ends it, through the console the REAL
// built binary serves, in Chromium against the paced `flood` provider (30 s of stream, so the job
// outlives the whole test). Assertions are requests, API-listed jobs, sessions and events and
// attributes, never prose; nothing waits for a fixed time.

interface Job {
  job_id: string;
  state: string;
}

const FLOOD = { count: 60_000, perSecond: 2_000 };

/** The session's jobs from the API. */
async function jobsOf(
  request: APIRequestContext,
  stack: Stack,
  id: string,
): Promise<Job[]> {
  const listed = await request.get(`${stack.serverURL}/sessions/${id}/jobs`);
  expect(listed.status()).toBe(200);
  return (await listed.json()) as Job[];
}

/** How many events the session's log holds. */
async function eventCount(
  request: APIRequestContext,
  stack: Stack,
  id: string,
): Promise<number> {
  const listed = await request.get(
    `${stack.serverURL}/sessions/${id}/events?after=-1`,
  );
  expect(listed.status()).toBe(200);
  return ((await listed.json()) as unknown[]).length;
}

test('a run survives a reload and an explicit cancel ends it, one request per click', async ({
  page,
  request,
}) => {
  await withStack(
    'flood',
    async (stack) => {
      const created = await request.post(`${stack.serverURL}/sessions`, {
        data: { provider: 'z.ai', model: 'glm-5.3', task: 'greet' },
      });
      expect(created.status()).toBe(200);
      const id = ((await created.json()) as { id: string }).id;
      const posts: string[] = [];
      page.on('request', (req) => {
        if (
          req.method() === 'POST' &&
          req.url().endsWith(`/sessions/${id}/jobs`)
        )
          posts.push(req.url());
      });

      await page.goto(`${stack.serverURL}/ui/sessions/${id}`);
      await page.getByRole('button', { name: 'Run', exact: true }).click();
      const jobState = page.locator('[data-control="job"]');
      await expect(jobState).toHaveAttribute('data-job-state', 'accepted');

      await page.reload();
      await expect(jobState).toHaveAttribute('data-job-state', 'accepted');
      const jobs = await jobsOf(request, stack, id);
      expect(jobs.map((j) => j.state)).toEqual(['accepted']);

      // The disconnect did not stop the job: its log keeps growing.
      const before = await eventCount(request, stack, id);
      await expect
        .poll(() => eventCount(request, stack, id))
        .toBeGreaterThan(before);

      await page.getByRole('button', { name: 'Cancel', exact: true }).click();
      await expect
        .poll(async () => (await jobsOf(request, stack, id))[0]?.state)
        .toBe('cancelled');
      await expect
        .poll(async () => {
          const got = await request.get(`${stack.serverURL}/sessions/${id}`);
          return ((await got.json()) as { status: string }).status;
        })
        .toBe('cancelled');
      expect(posts).toHaveLength(1);
    },
    { flood: FLOOD },
  );
});
