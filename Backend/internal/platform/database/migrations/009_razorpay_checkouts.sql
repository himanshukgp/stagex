-- Older demo registrations inherited the original 'razorpay' column default.
UPDATE payments SET provider = 'mock'
WHERE provider = 'razorpay' AND left(order_ref, 11) = 'order_mock_';

ALTER TABLE payments ADD COLUMN IF NOT EXISTS payment_id TEXT;
ALTER TABLE booking_payments ADD COLUMN IF NOT EXISTS payment_id TEXT;
CREATE UNIQUE INDEX IF NOT EXISTS payments_razorpay_order ON payments(order_ref) WHERE provider = 'razorpay';
CREATE UNIQUE INDEX IF NOT EXISTS payments_razorpay_payment ON payments(payment_id) WHERE payment_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS booking_payments_razorpay_payment ON booking_payments(payment_id) WHERE payment_id IS NOT NULL;
