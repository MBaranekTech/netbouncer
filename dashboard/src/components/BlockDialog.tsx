import { useState } from "react";
import {
  Alert,
  Button,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  MenuItem,
  Stack,
  TextField,
} from "@mui/material";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { apiErrorMessage, upsertBlock } from "../api";

const DURATIONS: { label: string; hours: number }[] = [
  { label: "1 hour", hours: 1 },
  { label: "6 hours", hours: 6 },
  { label: "24 hours", hours: 24 },
  { label: "7 days", hours: 7 * 24 },
  { label: "30 days", hours: 30 * 24 },
  { label: "1 year", hours: 365 * 24 },
];

type Props = {
  open: boolean;
  onClose: () => void;
  // Pre-filled and locked when re-blocking from the detail page.
  initialValue?: string;
};

// Manual block: POST /v1/blocks with source=dashboard. Exact IPs only —
// CIDR ranges are feed-managed (see the Ranges page).
export default function BlockDialog({ open, onClose, initialValue }: Props) {
  const qc = useQueryClient();
  const [value, setValue] = useState(initialValue ?? "");
  const [hours, setHours] = useState(24);
  const [note, setNote] = useState("");

  const create = useMutation({
    mutationFn: () =>
      upsertBlock({
        value: value.trim(),
        source: "dashboard",
        block_to: new Date(Date.now() + hours * 3600_000).toISOString(),
        reason: note ? { note } : undefined,
      }),
    onSuccess: (entry) => {
      qc.invalidateQueries({ queryKey: ["blocks"] });
      qc.invalidateQueries({ queryKey: ["block", entry.value] });
      handleClose();
    },
  });

  const handleClose = () => {
    setValue(initialValue ?? "");
    setHours(24);
    setNote("");
    create.reset();
    onClose();
  };

  return (
    <Dialog open={open} onClose={handleClose} maxWidth="xs" fullWidth>
      <DialogTitle>Block IP</DialogTitle>
      <DialogContent>
        <Stack spacing={2} sx={{ mt: 1 }}>
          <TextField
            label="IP address"
            placeholder="1.2.3.4 or 2001:db8::1"
            value={value}
            onChange={(e) => setValue(e.target.value)}
            disabled={!!initialValue}
            autoFocus={!initialValue}
            fullWidth
          />
          <TextField select label="Duration" value={hours} onChange={(e) => setHours(Number(e.target.value))} fullWidth>
            {DURATIONS.map((d) => (
              <MenuItem key={d.hours} value={d.hours}>
                {d.label}
              </MenuItem>
            ))}
          </TextField>
          <TextField label="Note (reason)" value={note} onChange={(e) => setNote(e.target.value)} fullWidth />
          {create.isError && <Alert severity="error">{apiErrorMessage(create.error)}</Alert>}
        </Stack>
      </DialogContent>
      <DialogActions>
        <Button onClick={handleClose}>Cancel</Button>
        <Button
          color="error"
          variant="contained"
          onClick={() => create.mutate()}
          disabled={!value.trim() || create.isPending}
        >
          Block
        </Button>
      </DialogActions>
    </Dialog>
  );
}
