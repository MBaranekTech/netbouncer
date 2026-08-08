import { useState } from "react";
import {
  Alert,
  Button,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  Stack,
  TextField,
} from "@mui/material";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { apiErrorMessage, blockRange } from "../api";

type Props = {
  open: boolean;
  onClose: () => void;
};

// Manual range block: POST /v1/ranges (stored with source=dashboard). Unlike
// IP blocks there is no duration — a range stays blocked until unblocked.
// The API normalizes the CIDR to its masked network address
// ("1.10.16.5/20" → "1.10.16.0/20") and rejects anything broader than the
// fat-finger floor (/8 for IPv4, /19 for IPv6).
export default function RangeBlockDialog({ open, onClose }: Props) {
  const qc = useQueryClient();
  const [cidr, setCidr] = useState("");
  const [note, setNote] = useState("");

  const create = useMutation({
    mutationFn: () => blockRange({ cidr: cidr.trim(), reason: note ? { note } : undefined }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["ranges"] });
      handleClose();
    },
  });

  const handleClose = () => {
    setCidr("");
    setNote("");
    create.reset();
    onClose();
  };

  return (
    <Dialog open={open} onClose={handleClose} maxWidth="xs" fullWidth>
      <DialogTitle>Block range</DialogTitle>
      <DialogContent>
        <Stack spacing={2} sx={{ mt: 1 }}>
          <TextField
            label="CIDR range"
            placeholder="203.0.113.0/24 or 2001:db8::/48"
            value={cidr}
            onChange={(e) => setCidr(e.target.value)}
            autoFocus
            fullWidth
            helperText="Blocked until unblocked — no expiry. Broadest allowed: /8 (IPv4), /19 (IPv6)."
          />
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
          disabled={!cidr.trim() || create.isPending}
        >
          Block
        </Button>
      </DialogActions>
    </Dialog>
  );
}
