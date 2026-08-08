import { useEffect, useState } from "react";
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
import { addAllow, AllowEntry, apiErrorMessage } from "../api";
import { reasonNote } from "../format";

type Props = {
  open: boolean;
  onClose: () => void;
  // When set, the dialog edits this entry (value locked, note editable —
  // POST upserts, latest version wins).
  editing?: AllowEntry | null;
};

export default function AllowDialog({ open, onClose, editing }: Props) {
  const qc = useQueryClient();
  const [value, setValue] = useState("");
  const [note, setNote] = useState("");

  useEffect(() => {
    if (open) {
      setValue(editing?.value ?? "");
      const n = reasonNote(editing?.reason);
      setNote(editing && n !== "—" ? n : "");
    }
  }, [open, editing]);

  const save = useMutation({
    mutationFn: () =>
      addAllow({ value: value.trim(), reason: note ? { note } : undefined }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["allowlist"] });
      save.reset();
      onClose();
    },
  });

  return (
    <Dialog open={open} onClose={onClose} maxWidth="xs" fullWidth>
      <DialogTitle>{editing ? "Edit whitelist entry" : "Add to whitelist"}</DialogTitle>
      <DialogContent>
        <Stack spacing={2} sx={{ mt: 1 }}>
          <TextField
            label="IP address"
            placeholder="1.2.3.4 or 2001:db8::1"
            value={value}
            onChange={(e) => setValue(e.target.value)}
            disabled={!!editing}
            autoFocus={!editing}
            fullWidth
          />
          <TextField label="Note (reason)" value={note} onChange={(e) => setNote(e.target.value)} fullWidth />
          {save.isError && <Alert severity="error">{apiErrorMessage(save.error)}</Alert>}
        </Stack>
      </DialogContent>
      <DialogActions>
        <Button onClick={onClose}>Cancel</Button>
        <Button
          variant="contained"
          onClick={() => save.mutate()}
          disabled={!value.trim() || save.isPending}
        >
          {editing ? "Save" : "Add"}
        </Button>
      </DialogActions>
    </Dialog>
  );
}
