// Intentionally violating fixture for `make web-test-contract-selftest`: exactly one no-given-context
// finding, because no enclosing describe title starts with `Given `. The checker skips this directory.
import { describe, expect, it } from 'vitest';

describe('HomeView', () => {
  it('renders the heading', () => {
    expect([0].length).toBe(1);
  });
});
