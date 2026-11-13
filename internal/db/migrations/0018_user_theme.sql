-- The user's colour theme: 'light' or 'dark'; NULL follows the device.
ALTER TABLE users ADD COLUMN theme TEXT CHECK (theme IN ('light', 'dark'));
