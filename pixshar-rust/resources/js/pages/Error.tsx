import { Box, Heading, Link, Text } from '@chakra-ui/react';
import { Head } from '@inertiajs/react';

export default function Error({ status }: { status: number }) {
    const title = status === 404 ? 'Page not found' : 'Unable to load this page';

    return (
        <Box as="main" mx="auto" maxW="xl" py="16" px="6">
            <Head title={title} />
            <Heading>{title}</Heading>
            <Text my="4">Pixshar · HTTP {status}</Text>
            <Link href="/">Home</Link>
        </Box>
    );
}
