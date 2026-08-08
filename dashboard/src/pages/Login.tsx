import { FormEvent, useState } from "react";
import { useNavigate } from "react-router";
import {
  Alert,
  Box,
  Button,
  Card,
  CardContent,
  Stack,
  TextField,
  Typography,
} from "@mui/material";
import ShieldIcon from "@mui/icons-material/Shield";
import { apiErrorMessage, getVersion } from "../api";
import { setToken } from "../auth";

// netbouncer-api uses static per-service bearer tokens (no login endpoint).
// The token is validated with a cheap authenticated call before it is stored.
export default function Login() {
  const navigate = useNavigate();
  const [token, setTokenValue] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);

  const onSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    setLoading(true);
    try {
      await getVersion(token.trim());
      setToken(token.trim());
      navigate("/");
    } catch (err) {
      setError(apiErrorMessage(err));
    } finally {
      setLoading(false);
    }
  };

  return (
    <Box
      sx={{
        minHeight: "100vh",
        display: "flex",
        alignItems: "center",
        justifyContent: "center",
        px: 2,
        bgcolor: "background.default",
        backgroundImage:
          "radial-gradient(ellipse 70% 45% at 50% -10%, rgba(255,181,71,0.13), transparent)",
      }}
    >
      <Card variant="outlined" sx={{ width: 440, borderTop: 3, borderTopColor: "primary.main" }}>
        <CardContent sx={{ p: 4 }}>
          <Stack alignItems="center" spacing={1} sx={{ mb: 1, textAlign: "center" }}>
            <ShieldIcon color="primary" sx={{ fontSize: 44 }} />
            <Typography variant="h5">NetBouncer</Typography>
            <Typography variant="overline" color="text.secondary">
              Edge blocklist console
            </Typography>
          </Stack>
          <Typography variant="body2" color="text.secondary" sx={{ mb: 3, textAlign: "center" }}>
            Paste the dashboard service token (the <code>dashboard</code> entry of the API&apos;s{" "}
            <code>API_AUTH_TOKENS</code>).
          </Typography>
          <form onSubmit={onSubmit}>
            <Stack spacing={2}>
              <TextField
                label="API token"
                type="password"
                value={token}
                onChange={(e) => setTokenValue(e.target.value)}
                autoFocus
                autoComplete="off"
                fullWidth
              />
              {error && <Alert severity="error">{error}</Alert>}
              <Button type="submit" variant="contained" disabled={!token.trim() || loading} fullWidth>
                {loading ? "Checking token..." : "Sign in"}
              </Button>
            </Stack>
          </form>
        </CardContent>
      </Card>
    </Box>
  );
}
