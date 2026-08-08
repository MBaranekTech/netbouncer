import { createTheme } from "@mui/material/styles";
import type {} from "@mui/x-data-grid/themeAugmentation";

// "Control tower" console theme.
//
// NetBouncer clears or denies traffic the way a tower clears aircraft, and the
// palette follows that reading: deep-navy night surfaces, one instrument-amber
// signal color for interaction, and strictly semantic status hues — red is
// reserved for blocking, green for allowing, cyan for automation (scoring /
// feeds). Faces: Space Grotesk for headings, IBM Plex Sans for UI text,
// JetBrains Mono for the data itself (IPs, CIDRs, timestamps).

export const tokens = {
  night: "#0A1424", // app background
  panel: "#111F36", // surfaces (rail, cards, dialogs, grid)
  inset: "#0D1930", // input wells
  line: "rgba(122, 152, 195, 0.16)", // hairlines
  signal: "#FFB547", // instrument amber — primary
  signalInk: "#241503", // text on amber
  alert: "#FF5D5D", // blocking / danger only
  allow: "#3ECF8E", // allow / success only
  auto: "#4CC3FF", // automation (scoring, feeds)
  text: "#E8EFF9",
  dim: "#93A5BE",
};

const mono = '"JetBrains Mono", ui-monospace, SFMono-Regular, Menlo, Consolas, monospace';
const display = '"Space Grotesk", "IBM Plex Sans", system-ui, sans-serif';
const body = '"IBM Plex Sans", system-ui, "Segoe UI", sans-serif';

export const theme = createTheme({
  palette: {
    mode: "dark",
    primary: { main: tokens.signal, contrastText: tokens.signalInk },
    secondary: { main: tokens.auto },
    error: { main: tokens.alert },
    warning: { main: tokens.signal },
    success: { main: tokens.allow },
    info: { main: tokens.auto },
    background: { default: tokens.night, paper: tokens.panel },
    divider: tokens.line,
    text: { primary: tokens.text, secondary: tokens.dim },
  },
  shape: { borderRadius: 10 },
  typography: {
    fontFamily: body,
    h4: { fontFamily: display, fontWeight: 700, letterSpacing: "-0.01em" },
    h5: { fontFamily: display, fontWeight: 700, letterSpacing: "-0.01em" },
    h6: { fontFamily: display, fontWeight: 600 },
    overline: { letterSpacing: "0.18em", fontWeight: 600 },
    button: { fontWeight: 600, letterSpacing: "0.04em" },
  },
  components: {
    MuiCssBaseline: {
      styleOverrides: `
        body {
          background-color: ${tokens.night};
          /* faint plotting-board dot grid; content panels sit on top */
          background-image: radial-gradient(rgba(122, 152, 195, 0.07) 1px, transparent 1px);
          background-size: 26px 26px;
        }
        ::selection { background: rgba(255, 181, 71, 0.35); }
        .mono { font-family: ${mono}; }
        @keyframes nb-lamp {
          0%, 100% { box-shadow: 0 0 0 0 rgba(255, 93, 93, 0.45); }
          50% { box-shadow: 0 0 0 6px rgba(255, 93, 93, 0); }
        }
        @media (prefers-reduced-motion: reduce) {
          .nb-lamp { animation: none !important; }
        }
      `,
    },
    MuiPaper: {
      defaultProps: { elevation: 0 },
      styleOverrides: {
        root: {
          backgroundImage: "none",
          border: `1px solid ${tokens.line}`,
        },
      },
    },
    MuiButton: {
      styleOverrides: {
        root: { borderRadius: 8 },
      },
    },
    MuiChip: {
      styleOverrides: {
        root: {
          borderRadius: 6,
          fontWeight: 600,
          fontSize: "0.68rem",
          letterSpacing: "0.08em",
          textTransform: "uppercase",
        },
      },
    },
    MuiOutlinedInput: {
      styleOverrides: {
        root: {
          backgroundColor: tokens.inset,
          "& .MuiOutlinedInput-notchedOutline": { borderColor: tokens.line },
        },
      },
    },
    MuiTooltip: {
      styleOverrides: {
        tooltip: {
          backgroundColor: "#1A2C4A",
          border: `1px solid ${tokens.line}`,
          fontSize: "0.75rem",
        },
      },
    },
    MuiAlert: {
      styleOverrides: {
        standardError: {
          backgroundColor: "rgba(255, 93, 93, 0.12)",
          border: `1px solid rgba(255, 93, 93, 0.4)`,
          borderLeft: `3px solid ${tokens.alert}`,
          color: tokens.text,
        },
      },
    },
    MuiDialog: {
      styleOverrides: {
        paper: {
          backgroundColor: tokens.panel,
          border: `1px solid ${tokens.line}`,
        },
      },
    },
    MuiListItemButton: {
      styleOverrides: {
        root: {
          borderRadius: 8,
          "&.Mui-selected": {
            backgroundColor: "rgba(255, 181, 71, 0.1)",
            "&:hover": { backgroundColor: "rgba(255, 181, 71, 0.16)" },
          },
        },
      },
    },
    MuiDataGrid: {
      styleOverrides: {
        root: {
          border: `1px solid ${tokens.line}`,
          backgroundColor: tokens.panel,
          "--DataGrid-rowBorderColor": tokens.line,
        },
        columnHeaders: {
          "& .MuiDataGrid-columnHeaderTitle": {
            textTransform: "uppercase",
            letterSpacing: "0.12em",
            fontSize: "0.68rem",
            fontWeight: 700,
            color: tokens.dim,
          },
        },
        row: {
          "&:hover": { backgroundColor: "rgba(255, 181, 71, 0.05)" },
        },
        cell: {
          "&:focus, &:focus-within": {
            outline: `1px solid ${tokens.signal}`,
            outlineOffset: -1,
          },
        },
      },
    },
  },
});
