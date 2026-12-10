import { expect, test } from '@playwright/test';
import { withStack } from './fixture/launcher';

// The timeline's scroll port bounds its own height, so the virtualiser mounts only the visible
// rows however many events the session holds. A real browser is needed: jsdom has no layout.

test('the timeline scroll port is bounded by the viewport and a rem cap', async ({
  page,
  request,
}) => {
  await withStack('success', async (stack) => {
    const created = await request.post(`${stack.serverURL}/sessions`, {
      data: { provider: 'z.ai', model: 'glm-5.3', task: 'greet' },
    });
    expect(created.status()).toBe(200);
    const id = ((await created.json()) as { id: string }).id;
    const run = await request.post(`${stack.serverURL}/sessions/${id}/run`, {
      data: {},
    });
    expect(run.status()).toBe(200);

    await page.setViewportSize({ width: 1280, height: 720 });
    await page.goto(`${stack.serverURL}/ui/sessions/${id}`);
    const port = page.locator('.event-timeline');
    await expect(port).toBeAttached();
    const sizer = page.locator('.event-timeline__sizer');
    await expect
      .poll(() => sizer.evaluate((el) => (el as HTMLElement).offsetHeight))
      .toBeGreaterThan(0);

    const rem = await page.evaluate(() =>
      parseFloat(getComputedStyle(document.documentElement).fontSize),
    );
    const cap = 32 * rem;
    const clientHeight = (): Promise<number> =>
      port.evaluate((el) => el.clientHeight);
    const content = await sizer.evaluate(
      (el) => (el as HTMLElement).offsetHeight,
    );

    const small = await clientHeight();
    expect(Math.abs(small - Math.min(0.6 * 720, cap))).toBeLessThanOrEqual(1);
    // An unbounded port equals its content height, so it would not exceed it.
    expect(small).toBeGreaterThan(content);

    await page.setViewportSize({ width: 1280, height: 1080 });
    await expect
      .poll(async () =>
        Math.abs((await clientHeight()) - Math.min(0.6 * 1080, cap)),
      )
      .toBeLessThanOrEqual(1);

    expect(stack.provider.forbiddenCalls()).toBe(0);
  });
});
