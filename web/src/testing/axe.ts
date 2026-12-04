import axe from 'axe-core';
import type { Result } from 'axe-core';

/**
 * Runs axe-core over the ATTACHED subtree `el` against the WCAG 2.0/2.1 A and AA rules and
 * returns the violations, so the caller asserts on them itself (`expect(await axeViolations(el))
 * .toEqual([])`) and a failure names the rule, its impact and the failing nodes.
 *
 * The element must be in the document (mount with `attachTo`): axe rejects a detached one
 * (`No elements found for include in page Context`) and skips hidden content by design, so a
 * subtree under `display: none` yields `[]`; mount the component in the state under test. Only
 * the rules tagged `wcag2a` or `wcag2aa` run. Two are disabled because jsdom has no layout:
 * `color-contrast` (no computed colours or geometry) and `region` (a mounted fragment is not a
 * landmark region); both are deferred to W6a's real-browser axe run. No other violation is
 * suppressed.
 *
 * @param el - the attached root of the subtree to audit
 * @returns axe's violations, each with its rule `id`, `impact`, `tags` and failing `nodes`
 */
export async function axeViolations(el: Element): Promise<Result[]> {
  const results = await axe.run(el, {
    runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa'] },
    rules: {
      'color-contrast': { enabled: false },
      region: { enabled: false },
    },
  });
  return results.violations;
}
