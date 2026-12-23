// Lightweight, dependency-free i18n. Translation keys ARE the English source
// strings, so English always renders (even for not-yet-translated keys) and
// other locales are just override dictionaries (English → translation). Adding
// a language is a single dictionary file; adding coverage is wrapping a string
// in t(). This mirrors how Pterodactyl grows translations by community
// contribution.
import { createContext, ReactNode, useCallback, useContext, useEffect, useState } from "react";
import { fr } from "./locales/fr";

export type Lang = "en" | "fr";

// Per-locale override dictionaries. English is the identity (keys are English),
// so it needs no dictionary.
const DICTS: Partial<Record<Lang, Record<string, string>>> = { fr };

export const LANGS: { code: Lang; label: string }[] = [
  { code: "en", label: "English" },
  { code: "fr", label: "Français" },
];

const STORAGE_KEY = "quetzal.lang";

// currentLang is the active language outside React, set as soon as it changes,
// for formatWhen.
let currentLang: Lang = "en";

// formatWhen formats a moment in the active language, not the browser's; a
// value that is no date reads as a dash.
export function formatWhen(when: string | number | Date, kind: "datetime" | "date" = "datetime"): string {
  const d = when instanceof Date ? when : new Date(when);
  if (isNaN(d.getTime())) return "—";
  return kind === "date" ? d.toLocaleDateString(currentLang) : d.toLocaleString(currentLang);
}

function detect(): Lang {
  const saved = localStorage.getItem(STORAGE_KEY);
  if (saved === "en" || saved === "fr") return saved;
  return navigator.language?.toLowerCase().startsWith("fr") ? "fr" : "en";
}

// langWasChosen says whether the language was picked here, not guessed from the
// browser's.
export const langWasChosen = () => localStorage.getItem(STORAGE_KEY) !== null;

export type TFunc = (key: string, vars?: Record<string, string | number>) => string;

// TNFunc picks the singular or the plural key for n by the active language's
// rules (in French, 0 and 1 take the singular), then translates it with n set.
export type TNFunc = (one: string, other: string, n: number, vars?: Record<string, string | number>) => string;

// DTFunc formats a moment in the active language, not the browser's: a French
// panel showed English dates to a browser set to English.
export type DTFunc = (when: string | number | Date, kind?: "datetime" | "date") => string;

interface Ctx {
  lang: Lang;
  setLang: (l: Lang) => void;
  t: TFunc;
  tn: TNFunc;
  dt: DTFunc;
}

const LocaleContext = createContext<Ctx | null>(null);

export function LocaleProvider({ children }: { children: ReactNode }) {
  const [lang, setLangState] = useState<Lang>(() => (currentLang = detect()));

  const setLang = useCallback((l: Lang) => {
    localStorage.setItem(STORAGE_KEY, l);
    currentLang = l;
    setLangState(l);
  }, []);

  // Reflect the active locale on <html lang> for accessibility / spellcheck.
  useEffect(() => {
    document.documentElement.lang = lang;
  }, [lang]);

  const t = useCallback<TFunc>(
    (key, vars) => {
      let s = DICTS[lang]?.[key] ?? key;
      if (vars) {
        for (const k of Object.keys(vars)) {
          // Use a replacement function, not a string: a value containing `$`
          // (e.g. a user-named cluster) must not be treated as a $-pattern.
          const v = String(vars[k]);
          s = s.replace(new RegExp(`\\{${k}\\}`, "g"), () => v);
        }
      }
      return s;
    },
    [lang],
  );

  const tn = useCallback<TNFunc>(
    (one, other, n, vars) => t(new Intl.PluralRules(lang).select(n) === "one" ? one : other, { ...vars, n }),
    [lang, t],
  );

  // lang is a dependency so that a component using dt renders again with it.
  const dt = useCallback<DTFunc>((when, kind = "datetime") => formatWhen(when, kind), [lang]); // eslint-disable-line react-hooks/exhaustive-deps

  return <LocaleContext.Provider value={{ lang, setLang, t, tn, dt }}>{children}</LocaleContext.Provider>;
}

export function useT(): Ctx {
  const ctx = useContext(LocaleContext);
  if (!ctx) throw new Error("useT must be used within a LocaleProvider");
  return ctx;
}

// LangSwitcher is a compact locale picker (used in the top bar and on the login
// screen).
export function LangSwitcher() {
  const { lang, setLang, t } = useT();
  return (
    <select
      aria-label={t("Language")}
      value={lang}
      onChange={(e) => setLang(e.target.value as Lang)}
      style={{ width: "auto" }}
    >
      {LANGS.map((l) => (
        <option key={l.code} value={l.code}>{l.label}</option>
      ))}
    </select>
  );
}
