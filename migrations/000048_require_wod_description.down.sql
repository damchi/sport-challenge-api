-- Back to an optional description (000041): every WOD keeps its own.
ALTER TABLE wods ALTER COLUMN description DROP NOT NULL;
