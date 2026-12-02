import {
    AlertDialog,
    AlertDialogClose,
    AlertDialogContent,
    AlertDialogDescription,
    AlertDialogTitle,
} from '@ui-sdk/react/alert-dialog';

interface ConfirmActionProps {
    open: boolean;
    title: string;
    description: string;
    cancelLabel?: string;
    confirmLabel?: string;
    destructive?: boolean;
    onCancel: () => void;
    onConfirm: () => void;
}

export default function ConfirmAction({
    open,
    title,
    description,
    cancelLabel = 'Cancel',
    confirmLabel = 'Confirm',
    destructive = false,
    onCancel,
    onConfirm,
}: ConfirmActionProps) {
    return (
        <AlertDialog
            open={open}
            onOpenChange={(next, details) => {
                if (next) return;
                if (details.returnValue === 'confirm') onConfirm();
                else onCancel();
            }}
        >
            <AlertDialogContent className="confirm-action">
                <AlertDialogTitle>{title}</AlertDialogTitle>
                <AlertDialogDescription>{description}</AlertDialogDescription>
                <div className="confirm-action-buttons">
                    <AlertDialogClose>{cancelLabel}</AlertDialogClose>
                    <AlertDialogClose value="confirm" data-destructive={destructive || undefined}>
                        {confirmLabel}
                    </AlertDialogClose>
                </div>
            </AlertDialogContent>
        </AlertDialog>
    );
}
