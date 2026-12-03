// Intentionally violating fixture for `make web-test-contract-selftest`: exactly one multi-expectation
// finding. Vitest never collects it (its include is src/**/*.spec.ts) and the checker skips this directory.
import { describe, expect, it } from 'vitest';

describe('HomeView', () => {
  describe('Given the placeholder view', () => {
    it('renders the heading', () => {
      expect(1).toBe(1);
      expect(2).toBe(2);
    });
  });
});
