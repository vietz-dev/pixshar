import { router, usePage } from '@inertiajs/react';

const navigation = {
    push: (url: string) => router.visit(url),
    replace: (url: string) => router.visit(url, { replace: true }),
};

export function useRouter() {
    return navigation;
}

export function useParams() {
    return usePage<{ routeParams?: Record<string, string> }>().props.routeParams ?? {};
}
