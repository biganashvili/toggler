import DefaultTheme from "vitepress/theme";
import { theme, useOpenapi } from "vitepress-openapi/client";
import "vitepress-openapi/dist/style.css";

export default {
  extends: DefaultTheme,
  enhanceApp({ app }) {
    // No playground: there is no public install to send requests to.
    useOpenapi({ config: { operation: { hiddenSlots: ["playground"] } } });
    theme.enhanceApp({ app });
  },
};
