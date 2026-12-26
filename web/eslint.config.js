// ESLint flat config. `jsdoc/require-jsdoc` on exported symbols enforces the
// documentation standard (docs/plan/documentation.md §2) for the UI, the same
// way revive's `exported` rule does for Go.
import js from "@eslint/js";
import jsdoc from "eslint-plugin-jsdoc";
import reactHooks from "eslint-plugin-react-hooks";
import globals from "globals";
import tseslint from "typescript-eslint";

const PALETTE = "slate|gray|zinc|neutral|stone|red|orange|amber|yellow|lime|green|emerald|teal|cyan|sky|blue|indigo|violet|purple|fuchsia|pink|rose";
const COLOUR = `/(^|[\\s:-])(${PALETTE})-[0-9]{2,3}\\b|-(white|black)\\b|#([0-9a-fA-F]{3}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})\\b|\\b(rgb|hsl)a?\\(/`;

export default tseslint.config(
  { ignores: ["node_modules", "coverage", "../internal/api/ui/dist"] },
  js.configs.recommended,
  ...tseslint.configs.recommended,
  {
    files: ["**/*.{ts,tsx}"],
    languageOptions: { globals: globals.browser },
    plugins: { "react-hooks": reactHooks, jsdoc },
    rules: {
      ...reactHooks.configs.recommended.rules,
      "jsdoc/require-jsdoc": [
        "error",
        {
          publicOnly: true,
          require: { FunctionDeclaration: true, ArrowFunctionExpression: true, ClassDeclaration: true },
          contexts: ["TSInterfaceDeclaration", "TSTypeAliasDeclaration"],
        },
      ],
    },
  },
  {
    // Colours live in src/index.css. heatmap.ts and flame.ts compute theirs: a ramp and a hue per service.
    files: ["src/**/*.{ts,tsx}"],
    ignores: ["src/lib/heatmap.ts", "src/lib/flame.ts", "**/*.test.{ts,tsx}"],
    rules: {
      "no-restricted-syntax": ["error", ...["Literal[value=", "TemplateElement[value.raw="].map((node) => ({ selector: `${node}${COLOUR}]`, message: "Name a role from src/index.css (text-mute, var(--color-bad)), not a colour." }))],
    },
  },
  {
    files: ["**/*.test.{ts,tsx}", "src/test/**"],
    rules: { "jsdoc/require-jsdoc": "off" },
  },
);
