import { expect, test, type Page } from '@playwright/test';
import { withStack, type Stack } from './fixture/launcher';

// Console specs drive the console the REAL built binary serves at /ui/ (make web-e2e embeds it
// before the build) in Chromium against the loopback fake provider. Every test launches its own
// stack and withStack always stops it. Fields are located by label and controls by role; the
// assertions are URLs, API-listed ids, element counts, visibility and counters, never rendered
// text. Nothing here runs a turn, so the fake provider must stay untouched.

/** The page a create journey lands on: a session page, never the create page (`new`) it starts on, which the same pattern would otherwise admit. */
const SESSION_PAGE = /\/ui\/sessions\/(?!new$)[^/]+$/;

/** The script tag of the BUILT console index: a module script from the hashed assets under /ui/. */
const BUILT_SCRIPT =
  /<script\s+type="module"[^>]*\ssrc="(\/ui\/assets\/[^"]+\.js)"/;

/** The session id of a session-page URL: the last path segment, which SESSION_PAGE guarantees is not empty. */
function sessionIdOf(url: string): string {
  const { pathname } = new URL(url);
  return pathname.slice(pathname.lastIndexOf('/') + 1);
}

/** Fills the console's create form (provider, model, task), activates create and returns the id of the session page the browser lands on. */
async function createThroughForm(page: Page, stack: Stack): Promise<string> {
  await page.goto(`${stack.serverURL}/ui/sessions/new`);
  await page.getByLabel('Provider', { exact: true }).fill('z.ai');
  await page.getByLabel('Model', { exact: true }).fill('glm-5.3');
  await page.getByLabel('Task', { exact: true }).fill('greet');
  await page.getByRole('button', { name: 'Create session' }).click();
  await page.waitForURL(SESSION_PAGE);
  return sessionIdOf(page.url());
}

test('GET /ui/ serves the built console index and its hashed script', async ({
  request,
}) => {
  await withStack('success', async (stack) => {
    const shell = await request.get(`${stack.serverURL}/ui/`);
    expect(shell.status()).toBe(200);
    expect(shell.headers()['content-type'] ?? '').toContain('text/html');
    const html = await shell.text();
    expect(html).toMatch(BUILT_SCRIPT);
    const script = BUILT_SCRIPT.exec(html)?.[1];
    if (script === undefined)
      throw new Error('the index names no built script');
    const asset = await request.get(`${stack.serverURL}${script}`);
    expect(asset.status()).toBe(200);
  });
});

test('the create form lands the browser on a session page the API lists', async ({
  page,
  request,
}) => {
  await withStack('success', async (stack) => {
    const id = await createThroughForm(page, stack);
    await expect(page.locator('dl')).toBeVisible();
    const listed = await request.get(`${stack.serverURL}/sessions`);
    expect(listed.status()).toBe(200);
    const rows = (await listed.json()) as { id: string }[];
    expect(rows.map((row) => row.id)).toContain(id);
  });
});

test('the list page links the created session exactly once', async ({
  page,
}) => {
  await withStack('success', async (stack) => {
    const id = await createThroughForm(page, stack);
    await page.goto(`${stack.serverURL}/ui/sessions`);
    await expect(page.locator(`a[href$="/sessions/${id}"]`)).toHaveCount(1);
  });
});

test('a deep link to the session page serves the console and renders its definition list', async ({
  page,
}) => {
  await withStack('success', async (stack) => {
    const id = await createThroughForm(page, stack);
    await page.goto('about:blank');
    const answer = await page.goto(`${stack.serverURL}/ui/sessions/${id}`);
    expect(answer?.status()).toBe(200);
    await expect(page.locator('dl')).toBeVisible();
  });
});

test('the browser journey makes no provider call', async ({ page }) => {
  await withStack('success', async (stack) => {
    const id = await createThroughForm(page, stack);
    await page.goto(`${stack.serverURL}/ui/sessions`);
    await page.goto(`${stack.serverURL}/ui/sessions/${id}`);
    await expect(page.locator('dl')).toBeVisible();
    expect(stack.provider.requests()).toBe(0);
    expect(stack.provider.forbiddenCalls()).toBe(0);
  });
});
