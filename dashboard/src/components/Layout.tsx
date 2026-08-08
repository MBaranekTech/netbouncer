import { ReactNode } from "react";
import {
  Alert,
  Box,
  Container,
  Divider,
  List,
  ListItemButton,
  ListItemIcon,
  ListItemText,
  Stack,
  Tooltip,
  Typography,
  useMediaQuery,
  useTheme,
} from "@mui/material";
import ShieldIcon from "@mui/icons-material/Shield";
import GppBadIcon from "@mui/icons-material/GppBad";
import LanIcon from "@mui/icons-material/Lan";
import VerifiedUserIcon from "@mui/icons-material/VerifiedUser";
import TravelExploreIcon from "@mui/icons-material/TravelExplore";
import LogoutIcon from "@mui/icons-material/Logout";
import { Link, useLocation, useNavigate } from "react-router";
import { useQuery } from "@tanstack/react-query";
import { clearToken } from "../auth";
import { getKillSwitch } from "../api";
import KillSwitchControl from "./KillSwitchControl";
import { tokens } from "../theme";

const NAV = [
  { to: "/", label: "Blocked IPs", icon: <GppBadIcon /> },
  { to: "/ranges", label: "Ranges", icon: <LanIcon /> },
  { to: "/allowlist", label: "Whitelist", icon: <VerifiedUserIcon /> },
  { to: "/check", label: "Check IP", icon: <TravelExploreIcon /> },
];

// Console shell: a fixed navigation rail on the left (collapsing to icons on
// small screens) with the kill switch in a hazard-marked block at the bottom.
export default function Layout({ children }: { children: ReactNode }) {
  const { pathname } = useLocation();
  const navigate = useNavigate();
  const theme = useTheme();
  const compact = useMediaQuery(theme.breakpoints.down("md"));

  // Shares the cache with KillSwitchControl (same query key).
  const ks = useQuery({ queryKey: ["killswitch"], queryFn: getKillSwitch, refetchInterval: 5_000 });

  const logout = () => {
    clearToken();
    navigate("/login");
  };

  return (
    <Box sx={{ display: "flex", minHeight: "100vh" }}>
      <Box
        component="nav"
        sx={{
          width: { xs: 76, md: 240 },
          flexShrink: 0,
          position: "sticky",
          top: 0,
          height: "100vh",
          display: "flex",
          flexDirection: "column",
          bgcolor: "background.paper",
          borderRight: 1,
          borderColor: "divider",
          px: 1.5,
          py: 2,
        }}
      >
        <Stack
          direction="row"
          spacing={1.25}
          alignItems="center"
          sx={{ px: 1, mb: 2, justifyContent: { xs: "center", md: "flex-start" } }}
        >
          <ShieldIcon color="primary" />
          <Box sx={{ display: { xs: "none", md: "block" } }}>
            <Typography variant="h6" sx={{ lineHeight: 1.1 }}>
              NetBouncer
            </Typography>
            <Typography variant="overline" color="text.secondary" sx={{ fontSize: "0.58rem" }}>
              Edge blocklist console
            </Typography>
          </Box>
        </Stack>
        <Divider sx={{ mb: 1.5 }} />

        <List sx={{ p: 0 }}>
          {NAV.map((item) => (
            <Tooltip key={item.to} title={compact ? item.label : ""} placement="right">
              <ListItemButton
                component={Link}
                to={item.to}
                selected={pathname === item.to}
                sx={{ mb: 0.5, justifyContent: { xs: "center", md: "flex-start" } }}
              >
                <ListItemIcon
                  sx={{
                    minWidth: { xs: 0, md: 36 },
                    color: pathname === item.to ? "primary.main" : "text.secondary",
                  }}
                >
                  {item.icon}
                </ListItemIcon>
                <ListItemText primary={item.label} sx={{ display: { xs: "none", md: "block" } }} />
              </ListItemButton>
            </Tooltip>
          ))}
        </List>

        <Box sx={{ flexGrow: 1 }} />

        {/* Emergency stop: hazard-marked so it reads as machinery, not navigation. */}
        <Box
          className={ks.data?.enabled ? "nb-lamp" : undefined}
          sx={{
            p: 1.25,
            mb: 1.5,
            borderRadius: 2,
            border: "1px solid rgba(255, 93, 93, 0.4)",
            background: `repeating-linear-gradient(135deg, rgba(255,93,93,0.07) 0 10px, transparent 10px 20px)`,
            animation: ks.data?.enabled ? "nb-lamp 2s ease-in-out infinite" : "none",
            textAlign: "center",
          }}
        >
          <Typography
            variant="overline"
            sx={{
              display: { xs: "none", md: "block" },
              color: tokens.alert,
              fontSize: "0.58rem",
              lineHeight: 1.6,
            }}
          >
            Emergency stop
          </Typography>
          <KillSwitchControl compact={compact} />
        </Box>

        <Divider sx={{ mb: 1 }} />
        <Tooltip title={compact ? "Sign out" : ""} placement="right">
          <ListItemButton onClick={logout} sx={{ justifyContent: { xs: "center", md: "flex-start" } }}>
            <ListItemIcon sx={{ minWidth: { xs: 0, md: 36 }, color: "text.secondary" }}>
              <LogoutIcon fontSize="small" />
            </ListItemIcon>
            <ListItemText primary="Sign out" sx={{ display: { xs: "none", md: "block" } }} />
          </ListItemButton>
        </Tooltip>
      </Box>

      <Box sx={{ flex: 1, minWidth: 0 }}>
        {ks.data?.enabled && (
          <Alert severity="error" square sx={{ borderLeft: 0, borderRight: 0, borderTop: 0 }}>
            Kill switch is engaged — automatic (scoring/feed) blocking is disabled. Manual blocks are still
            enforced.
          </Alert>
        )}
        <Container maxWidth="lg" sx={{ py: 4 }}>
          {children}
        </Container>
      </Box>
    </Box>
  );
}
