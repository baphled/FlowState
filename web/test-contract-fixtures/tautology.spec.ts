// Intentionally violating fixture for `make web-test-contract-selftest`: exactly one tautology finding.
// Vitest never collects it (its include is src/**/*.spec.ts) and the checker skips this directory.
import { describe, expect, it } from 'vitest';

describe('HomeView', () => {
  describe('Given the placeholder view', () => {
    it('renders the heading', () => {
      expect(true).toBe(true);
    });
  });
});
