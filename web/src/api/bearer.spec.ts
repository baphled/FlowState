import { describe, expect, it } from 'vitest';
import { bearer, bearerOf } from './bearer';

// The W1g.4 helper oracle: header values only, never rendered text.

describe('bearer', () => {
  describe('Given a token', () => {
    it('returns the Authorization header', () => {
      expect(bearer('abc')).toEqual({ Authorization: 'Bearer abc' });
    });
  });

  describe('Given no token', () => {
    it('returns an empty record', () => {
      expect(bearer(undefined)).toEqual({});
    });
  });
});

describe('bearerOf', () => {
  describe('Given a Headers init', () => {
    it('reads the token', () => {
      const init = { headers: new Headers({ Authorization: 'Bearer t1' }) };
      expect(bearerOf('/x', init)).toBe('t1');
    });
  });

  describe('Given a pair-array init', () => {
    it('reads the token', () => {
      const init: RequestInit = {
        headers: [['Authorization', 'Bearer t2']],
      };
      expect(bearerOf('/x', init)).toBe('t2');
    });
  });

  describe('Given a record init with a lower-case name', () => {
    it('reads the token', () => {
      const init = { headers: { authorization: 'Bearer t3' } };
      expect(bearerOf('/x', init)).toBe('t3');
    });
  });

  describe('Given a Request input', () => {
    it('reads the token from its headers', () => {
      const input = new Request('http://localhost/x', {
        headers: { Authorization: 'Bearer t4' },
      });
      expect(bearerOf(input)).toBe('t4');
    });
  });

  describe('Given no Authorization header', () => {
    it('returns undefined', () => {
      expect(bearerOf('/x', { headers: { Accept: '*/*' } })).toBeUndefined();
    });
  });

  describe('Given no init at all', () => {
    it('returns undefined', () => {
      expect(bearerOf('/x')).toBeUndefined();
    });
  });

  describe('Given a non-Bearer scheme', () => {
    it('returns undefined', () => {
      const init = { headers: { Authorization: 'Basic abc' } };
      expect(bearerOf('/x', init)).toBeUndefined();
    });
  });
});
