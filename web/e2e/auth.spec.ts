import { expect, test } from '@playwright/test';
import { withStack } from './fixture/launcher';

// With a serve token set the API answers 401 to every request without it, so the console must
// carry the token the user signs in with. The real built binary runs with a serve token; the
// assertions are URLs, request headers' outcomes, API-listed ids, attributes, visibility and
// counters, never rendered text. withStack always stops the stack.

const TOKEN = 'e2e-serve-token';

/** The page a create journey lands on: a session page, never the create page (`new`). */
const SESSION_PAGE = /\/ui\/sessions\/(?!new$)[^/]+$/;

test('signing in with the serve token lets the console create and list a session', async ({
  page,
  request,
}) => {
  await withStack(
    'success',
    async (stack) => {
      await page.goto(`${stack.serverURL}/ui/sessions`);
      await expect(page.getByRole('alert')).toBeVisible();

      await page.goto(`${stack.serverURL}/ui/sign-in?redirect=/sessions/new`);
      await page.getByLabel('Access token', { exact: true }).fill(TOKEN);
      await page.getByRole('button', { name: 'Save' }).click();
      await page.waitForURL(`${stack.serverURL}/ui/sessions/new`);

      await page.getByLabel('Provider', { exact: true }).fill('z.ai');
      await page.getByLabel('Model', { exact: true }).fill('glm-5.3');
      await page.getByLabel('Task', { exact: true }).fill('greet');
      await page.getByRole('button', { name: 'Create session' }).click();
      await page.waitForURL(SESSION_PAGE);
      const id = new URL(page.url()).pathname.split('/').pop() ?? '';

      // The detail loaded with the token: the session page's definition list is visible.
      await expect(page.locator('dl')).toBeVisible();

      const listed = await request.get(`${stack.serverURL}/sessions`, {
        headers: { Authorization: `Bearer ${TOKEN}` },
      });
      expect(listed.status()).toBe(200);
      const rows = (await listed.json()) as { id: string }[];
      expect(rows.map((row) => row.id)).toContain(id);

      await page.goto(`${stack.serverURL}/ui/sessions`);
      // The reload dropped nothing: sessionStorage lasts the tab, so the list loads signed in.
      await expect(page.locator(`a[href$="/sessions/${id}"]`)).toHaveCount(1);
      expect(stack.provider.forbiddenCalls()).toBe(0);
    },
    { serveToken: TOKEN },
  );
});
