import { fileURLToPath } from 'node:url';
import { expect, test, type Page } from '@playwright/test';
import { withStack, type Stack } from './fixture/launcher';

// Real-browser accessibility gate: axe-core runs in Chromium against the pages the built binary
// serves, with every WCAG 2.0 and 2.1 level A and AA rule on (colour contrast and region
// included, none disabled), and any violation fails the test. axe is injected from the pinned
// package; bypassCSP applies to this file's test context only, the served CSP is unchanged.
// Pages are awaited by role, never by fixed delays. Nothing here may reach a provider.

test.use({ bypassCSP: true });

const AXE_PATH = fileURLToPath(
  new URL('../node_modules/axe-core/axe.min.js', import.meta.url),
);

const TAGS = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'];

/** One violation reduced to what a failure must name: the rule, its impact and the offending selectors. */
interface Summary {
  id: string;
  impact: string | null | undefined;
  targets: string[];
}

/** Runs axe over the page's document; returns the violation summary and the incomplete count. */
async function audit(
  page: Page,
): Promise<{ violations: Summary[]; incomplete: number }> {
  await page.addScriptTag({ path: AXE_PATH });
  return page.evaluate(async (tags) => {
    const axe = (
      window as unknown as {
        axe: {
          run: (
            context: Document,
            options: unknown,
          ) => Promise<{
            violations: {
              id: string;
              impact?: string | null;
              nodes: { target: unknown[] }[];
            }[];
            incomplete: unknown[];
          }>;
        };
      }
    ).axe;
    const result = await axe.run(document, {
      runOnly: { type: 'tag', values: tags },
    });
    return {
      violations: result.violations.map((violation) => ({
        id: violation.id,
        impact: violation.impact,
        targets: violation.nodes.map((node) => node.target.join(' ')),
      })),
      incomplete: result.incomplete.length,
    };
  }, TAGS);
}

/** Gates the page: zero violations, with the incomplete count recorded as an annotation. */
async function expectAccessible(page: Page, stack: Stack): Promise<void> {
  const result = await audit(page);
  test.info().annotations.push({
    type: 'axe-incomplete',
    description: String(result.incomplete),
  });
  expect(result.violations).toEqual([]);
  expect(stack.provider.forbiddenCalls()).toBe(0);
}

/** Creates a session through the API and returns its id. */
async function createSession(page: Page, stack: Stack): Promise<string> {
  const created = await page.request.post(`${stack.serverURL}/sessions`, {
    data: { provider: 'z.ai', model: 'glm-5.3', task: 'greet' },
  });
  expect(created.status()).toBe(200);
  return ((await created.json()) as { id: string }).id;
}

test('the sessions list has no accessibility violations', async ({ page }) => {
  await withStack('success', async (stack) => {
    await createSession(page, stack);
    await page.goto(`${stack.serverURL}/ui/sessions`);
    await expect(page.getByRole('listitem').first()).toBeVisible();
    await expectAccessible(page, stack);
  });
});

test('the new-session form has no accessibility violations, empty or refused', async ({
  page,
}) => {
  await withStack('success', async (stack) => {
    await page.goto(`${stack.serverURL}/ui/sessions/new`);
    await expect(page.locator('[data-field="task"] textarea')).toBeVisible();
    await expectAccessible(page, stack);

    await page.getByRole('button', { name: 'Create session' }).click();
    await expect(
      page.locator('[data-field="task"]').getByRole('alert'),
    ).toBeVisible();
    await expectAccessible(page, stack);
  });
});

test('a session page after one turn has no accessibility violations', async ({
  page,
}) => {
  await withStack('success', async (stack) => {
    const id = await createSession(page, stack);
    const run = await page.request.post(
      `${stack.serverURL}/sessions/${id}/run`,
      { data: {} },
    );
    expect(run.status()).toBe(200);
    await page.goto(`${stack.serverURL}/ui/sessions/${id}`);
    await expect(page.locator('dl')).toBeVisible();
    await expect(
      page.locator('.event-timeline').getByRole('listitem').first(),
    ).toBeVisible();
    await expect(
      page.getByRole('button', { name: 'Run', exact: true }),
    ).toBeVisible();
    await expect(
      page.getByRole('region', { name: 'Child sessions' }),
    ).toBeVisible();
    await expectAccessible(page, stack);
  });
});

test('the sign-in page has no accessibility violations', async ({ page }) => {
  await withStack('success', async (stack) => {
    await page.goto(`${stack.serverURL}/ui/sign-in`);
    await expect(
      page.getByLabel('Access token', { exact: true }),
    ).toBeVisible();
    await expectAccessible(page, stack);
  });
});

test('the console root has no accessibility violations', async ({ page }) => {
  await withStack('success', async (stack) => {
    await page.goto(`${stack.serverURL}/ui/`);
    await expect(
      page.getByRole('navigation', { name: 'Console' }),
    ).toBeVisible();
    await expectAccessible(page, stack);
  });
});
