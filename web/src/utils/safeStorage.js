export const safeStorage = {
  getItem(key, fallback = null) {
    try {
      const value = localStorage.getItem(key);
      return value === null ? fallback : value;
    } catch {
      return fallback;
    }
  },
  setItem(key, value) {
    try {
      localStorage.setItem(key, String(value));
    } catch {
      /* storage unavailable or quota exceeded */
    }
  },
};

export const { getItem, setItem } = safeStorage;
export default safeStorage;
