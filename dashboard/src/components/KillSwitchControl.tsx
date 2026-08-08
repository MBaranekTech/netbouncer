import { useState } from "react";
import {
  Alert,
  Button,
  Dialog,
  DialogActions,
  DialogContent,
  DialogContentText,
  DialogTitle,
  IconButton,
  TextField,
  Tooltip,
} from "@mui/material";
import PowerSettingsNewIcon from "@mui/icons-material/PowerSettingsNew";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { apiErrorMessage, getKillSwitch, setKillSwitch } from "../api";

// One button that disables all automatic (scoring/feed) blocking via the
// API — the emergency brake for a misbehaving scoring engine. Manual blocks
// keep working while the switch is engaged. `compact` renders an icon-only
// trigger for the collapsed navigation rail.
export default function KillSwitchControl({ compact = false }: { compact?: boolean }) {
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const [reason, setReason] = useState("");

  const ks = useQuery({
    queryKey: ["killswitch"],
    queryFn: getKillSwitch,
    refetchInterval: 5_000,
  });
  const enabled = ks.data?.enabled ?? false;

  const toggle = useMutation({
    mutationFn: () => setKillSwitch({ enabled: !enabled, reason: reason || undefined }),
    onSuccess: (next) => {
      qc.setQueryData(["killswitch"], next);
      qc.invalidateQueries({ queryKey: ["blocks"] });
      setOpen(false);
      setReason("");
    },
  });

  return (
    <>
      <Tooltip
        title={
          enabled
            ? "Automatic blocking is disabled. Click to re-enable."
            : "Emergency stop: disable all automatic (scoring/feed) blocking."
        }
      >
        <span>
          {compact ? (
            <IconButton
              color="error"
              onClick={() => setOpen(true)}
              disabled={ks.isLoading}
              sx={{
                border: 1,
                borderColor: "error.main",
                bgcolor: enabled ? "error.main" : "transparent",
                color: enabled ? "#fff" : "error.main",
                "&:hover": { bgcolor: enabled ? "error.dark" : "rgba(255,93,93,0.12)" },
              }}
            >
              <PowerSettingsNewIcon fontSize="small" />
            </IconButton>
          ) : (
            <Button
              color="error"
              variant={enabled ? "contained" : "outlined"}
              startIcon={<PowerSettingsNewIcon />}
              onClick={() => setOpen(true)}
              disabled={ks.isLoading}
              fullWidth
            >
              {enabled ? "Kill switch ON" : "Kill switch"}
            </Button>
          )}
        </span>
      </Tooltip>

      <Dialog open={open} onClose={() => setOpen(false)} maxWidth="xs" fullWidth>
        <DialogTitle>{enabled ? "Disengage kill switch?" : "Engage kill switch?"}</DialogTitle>
        <DialogContent>
          <DialogContentText sx={{ mb: 2 }}>
            {enabled
              ? "Automatic blocking will be re-enabled. Scoring blocks still within their window and feed ranges will be enforced at the edge again."
              : "All automatic blocking will be disabled: scoring writes are rejected by the API, feed syncs are paused, and existing automatic blocks (including feed CIDR ranges) stop being enforced at the edge. Manual blocks stay active."}
          </DialogContentText>
          <TextField
            label="Reason (audit log)"
            value={reason}
            onChange={(e) => setReason(e.target.value)}
            fullWidth
            autoFocus
          />
          {toggle.isError && (
            <Alert severity="error" sx={{ mt: 2 }}>
              {apiErrorMessage(toggle.error)}
            </Alert>
          )}
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setOpen(false)}>Cancel</Button>
          <Button
            color="error"
            variant="contained"
            onClick={() => toggle.mutate()}
            disabled={toggle.isPending}
          >
            {enabled ? "Re-enable automatic blocking" : "Disable automatic blocking"}
          </Button>
        </DialogActions>
      </Dialog>
    </>
  );
}
