import { mkdir, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import {
  expect,
  test,
  type APIRequestContext,
  type Page,
} from '@playwright/test';
import { withStack, type Stack } from './fixture/launcher';

// W7b: a swarm validated and started from the console as a durable job on its parent session,
// through the REAL built binary, in Chromium against the loopback fake provider. Assertions are
// requests, API-listed jobs and sessions, roles and attributes, never prose; nothing waits for a
// fixed time. The synchronous swarm run route is never called.

interface Job {
  job_id: string;
  state: string;
}

/** The two-packet manifest of the serve tests, whose one gate runs `gate`. */
const manifest = (gate: string): string => `name: e2e-swarm
scope: example.serve
coordinator: coordinator
packets:
  - id: read
    scope: example.serve.read
    role: reader
    task: "Read README.md."
    source_sha256: 4f95c5442045828a47c409ef37572ccb809942d96bd4b7c67745090dccfdaaa5
  - id: review
    scope: example.serve.review
    role: reviewer
    task: "Review README.md."
    source_sha256: 022a5a735ed3446b3077b7beb71d1f24e2ec6b939dc520f0f46c0c2ecfffd188
    prerequisites: [read]
gates:
  - name: gate
    description: the swarm gate
    command: ${gate}
`;

/** Writes `body` as a manifest in the test's own output directory and returns its absolute path. */
async function written(name: string, body: string): Promise<string> {
  const dir = test.info().outputPath();
  await mkdir(dir, { recursive: true });
  const path = join(dir, name);
  await writeFile(path, body);
  return path;
}

/** Creates a session through the API and returns its id; it is an active root. */
async function created(
  request: APIRequestContext,
  stack: Stack,
): Promise<string> {
  const res = await request.post(`${stack.serverURL}/sessions`, {
    data: { provider: 'z.ai', model: 'glm-5.3', task: 'greet' },
  });
  expect(res.status()).toBe(200);
  return ((await res.json()) as { id: string }).id;
}

/** The session's jobs from the API. */
async function jobsOf(
  request: APIRequestContext,
  stack: Stack,
  id: string,
): Promise<Job[]> {
  const res = await request.get(`${stack.serverURL}/sessions/${id}/jobs`);
  expect(res.status()).toBe(200);
  return (await res.json()) as Job[];
}

/** The session's status from the API. */
async function statusOf(
  request: APIRequestContext,
  stack: Stack,
  id: string,
): Promise<string> {
  const res = await request.get(`${stack.serverURL}/sessions/${id}`);
  return ((await res.json()) as { status: string }).status;
}

/** Records every request the page makes that the packet constrains. */
function watched(page: Page, id: string) {
  const seen = { starts: [] as string[], swarmRuns: 0, validates: 0 };
  page.on('request', (req) => {
    const url = new URL(req.url());
    if (req.method() !== 'POST') return;
    if (url.pathname === `/sessions/${id}/jobs`)
      seen.starts.push(req.postData() ?? '');
    if (url.pathname === '/swarm/run') seen.swarmRuns += 1;
    if (url.pathname === '/swarm/validate') seen.validates += 1;
  });
  return seen;
}

/** Types the path and budget and validates, then waits for the verdict's attribute. */
async function validate(page: Page, path: string): Promise<void> {
  await page.getByLabel('Swarm manifest path').fill(path);
  await page.getByLabel('Swarm budget').fill('100');
  await page.getByRole('button', { name: 'Validate', exact: true }).click();
}

test('a validated swarm starts once as a durable job, completes and lists two children', async ({
  page,
  request,
}) => {
  const path = await written('ok.yaml', manifest("'true'"));
  await withStack('success', async (stack) => {
    const id = await created(request, stack);
    const seen = watched(page, id);
    await page.goto(`${stack.serverURL}/ui/sessions/${id}`);

    const start = page.getByRole('button', { name: 'Start swarm' });
    await expect(start).toBeDisabled();
    await validate(page, path);
    await expect(page.locator('[data-control="swarm"]')).toHaveAttribute(
      'data-swarm-name',
      'e2e-swarm',
    );
    expect(seen.starts).toHaveLength(0);
    await expect(start).toBeEnabled();
    await start.click();

    await expect
      .poll(async () => (await jobsOf(request, stack, id))[0]?.state)
      .toBe('completed');
    await page.reload();
    await expect(
      page.getByRole('list', { name: 'Children' }).getByRole('listitem'),
    ).toHaveCount(2);
    expect(await statusOf(request, stack, id)).toBe('active');
    expect(seen.starts).toHaveLength(1);
    expect(JSON.parse(seen.starts[0] ?? '{}')).toEqual({
      command_id: expect.any(String),
      swarm: { path, budget: 100 },
    });
    expect(seen.swarmRuns).toBe(0);
  });
});

test('an invalid manifest keeps Start disabled and starts nothing', async ({
  page,
  request,
}) => {
  const path = await written('bad.yaml', 'name: nothing\n');
  await withStack('success', async (stack) => {
    const id = await created(request, stack);
    const seen = watched(page, id);
    await page.goto(`${stack.serverURL}/ui/sessions/${id}`);
    await validate(page, path);
    await expect(page.getByRole('alert')).toHaveCount(1);
    await expect(
      page.getByRole('button', { name: 'Start swarm' }),
    ).toBeDisabled();
    expect([seen.validates, seen.starts.length, seen.swarmRuns]).toEqual([
      1, 0, 0,
    ]);
    expect(await jobsOf(request, stack, id)).toEqual([]);
  });
});

test('Cancel in the run controls ends a swarm whose gate sleeps, leaving the parent active', async ({
  page,
  request,
}) => {
  const path = await written('sleep.yaml', manifest("'sleep 60'"));
  await withStack('success', async (stack) => {
    const id = await created(request, stack);
    const seen = watched(page, id);
    await page.goto(`${stack.serverURL}/ui/sessions/${id}`);
    await validate(page, path);
    const start = page.getByRole('button', { name: 'Start swarm' });
    await expect(start).toBeEnabled();
    await start.click();

    const job = page.locator('[data-control="job"]');
    await expect(job).toHaveAttribute('data-job-state', 'accepted');
    await page.getByRole('button', { name: 'Cancel', exact: true }).click();
    await expect
      .poll(async () => (await jobsOf(request, stack, id))[0]?.state)
      .toBe('cancelled');
    await expect(job).toHaveCount(0);
    expect(await statusOf(request, stack, id)).toBe('active');
    expect(seen.starts).toHaveLength(1);
    expect(seen.swarmRuns).toBe(0);
  });
});
